package engine

import (
	"fmt"
	"strings"

	"github.com/saltbo/midwatch/internal/store"
)

// What the core itself gives as a reason is kept in the database as the words
// agents read. Said knows them again by these same constants, so that an app can
// say them in the language of its user. Databases hold them: a wording that
// changes has to stay known here as well.
const (
	wordsBefore     = "it was there before you were"
	wordsUnsaid     = "the secretary could not say: "
	wordsSilent     = "the secretary said nothing of it"
	wordsUnstarted  = "could not be started: "
	wordsNoSession  = "No session could be started for it: "
	wordsBrokeOff   = "Its session broke off for good: "
	wordsUnreported = "Its session ended again and again without saying how the job stands. Its last words:\n"
	wordsStopped    = "Midwatch stopped while it was starting"
	wordsLeft       = "it left the queue"
	wordsMoved      = "the job is %s now"
)

// Reason is a reason the core gives itself.
type Reason string

// The reasons there are.
const (
	Before     Reason = "before"     // it was there when its connection was made
	Unsaid     Reason = "unsaid"     // the secretary could not be asked
	Silent     Reason = "silent"     // the secretary left it out
	Unstarted  Reason = "unstarted"  // a session did not start, and is tried again
	NoSession  Reason = "no-session" // no session started, however often it was tried
	BrokeOff   Reason = "broke-off"  // the session failed for good
	Unreported Reason = "unreported" // the session never said how its job stands
	Stopped    Reason = "stopped"    // the core stopped meanwhile
	Left       Reason = "left"       // the job was taken out of the queue meanwhile
	Requeued   Reason = "requeued"   // the job of a mail began anew
	Cancelled  Reason = "cancelled"  // the job of a mail was given up
)

var whole = map[string]Reason{
	wordsBefore: Before, wordsSilent: Silent, wordsStopped: Stopped, wordsLeft: Left,
	fmt.Sprintf(wordsMoved, store.JobQueued): Requeued, fmt.Sprintf(wordsMoved, store.JobCancelled): Cancelled,
}

var opening = map[string]Reason{
	wordsUnsaid: Unsaid, wordsUnstarted: Unstarted, wordsNoSession: NoSession, wordsBrokeOff: BrokeOff, wordsUnreported: Unreported,
}

// Said returns which reason of the core a text gives, and what follows it that
// is not the core's own. The reason is empty when somebody else wrote the text.
func Said(text string) (Reason, string) {
	if r, ok := whole[text]; ok {
		return r, ""
	}
	for words, r := range opening {
		if rest, ok := strings.CutPrefix(text, words); ok {
			return r, rest
		}
	}
	return "", text
}

// What a Wait can be for.
const (
	WaitJob      = "job"      // another job, which is not done
	WaitProvider = "provider" // the runtime does not have the provider
	WaitHours    = "5h"       // the provider's 5-hour limit
	WaitWeek     = "7d"       // the provider's week, less what is kept for the user
	WaitBarred   = "barred"   // the fleet may not use the provider
	WaitShare    = "share"    // the fleet's share of the provider's week is used up
)

// Wait is one thing that keeps a job in the queue.
type Wait struct {
	For      string  `json:"for"`
	Job      int64   `json:"job,omitempty"`
	Status   string  `json:"status,omitempty"` // of that job
	Provider string  `json:"provider,omitempty"`
	Runtime  string  `json:"runtime,omitempty"`
	Used     float64 `json:"used,omitempty"`  // percent
	Share    int     `json:"share,omitempty"` // percent: what the fleet has, or what is kept
}

// text is a wait as mw tells it.
func (w Wait) text(f store.Fleet) string {
	name := title(w.Provider)
	switch w.For {
	case WaitJob:
		return fmt.Sprintf("after job %d, which is %s", w.Job, w.Status)
	case WaitProvider:
		return fmt.Sprintf("%s has no provider %q", w.Runtime, w.Provider)
	case WaitHours:
		return fmt.Sprintf(say(f, "%s's 5-hour limit is %.0f%% used", "%s 的 5 小时额度已用 %.0f%%"), name, w.Used)
	case WaitWeek:
		return fmt.Sprintf(say(f, "%s's week is %.0f%% used, and %d%% is kept for you", "%s 的周额度已用 %.0f%%，其中 %d%% 给你留着"), name, w.Used, w.Share)
	case WaitBarred:
		return fmt.Sprintf(say(f, "This fleet may not use %s", "这支舰队不能用 %s"), name)
	case WaitShare:
		return fmt.Sprintf(say(f, "This fleet used its %d%% of %s's week", "这支舰队用完了自己的 %d%% %s 周额度"), w.Share, name)
	}
	return w.For
}

// noteOf is what mw says of the waits of a job. Of the jobs before it, the
// first is enough.
func noteOf(f store.Fleet, waits []Wait) string {
	var out []string
	for _, w := range waits {
		out = append(out, w.text(f))
		if w.For == WaitJob {
			break
		}
	}
	return strings.Join(out, "; ")
}

// noteNow is what mw says a job waits for, or why it stopped. On a job in the
// queue the database holds what dispatch found when it last had a free seat, so
// the waits are worked out anew. Where that fails, what is held has to do: the
// rest of what was asked for is still worth telling.
func (e *Engine) noteNow(f store.Fleet, set Settings, j store.Job) string {
	if j.Status != store.JobQueued {
		return j.Note
	}
	waits, err := e.Waits(f, set, j)
	switch {
	case err != nil:
		return j.Note
	case len(waits) > 0:
		return noteOf(f, waits)
	}
	// Only the core writes on a job in the queue. What it wrote of the waits is
	// out of date once there are none.
	if why, _ := Said(j.Note); why == "" {
		return ""
	}
	return j.Note
}

// waits returns what keeps a job in the queue, or the model it can begin with.
func (e *Engine) waits(f store.Fleet, set Settings, j store.Job) (store.Model, []Wait, error) {
	var out []Wait
	for _, id := range j.After {
		first, err := store.Get[store.Job](e.Store, id)
		if err != nil {
			return store.Model{}, nil, err
		}
		if first.Status != store.JobDone {
			out = append(out, Wait{For: WaitJob, Job: id, Status: first.Status})
		}
	}
	if len(out) > 0 {
		return store.Model{}, out, nil
	}
	list, err := models(or(j.Model, set.Crew))
	if err != nil {
		return store.Model{}, nil, err
	}
	if j.Backup != "" {
		b, err := models(j.Backup)
		if err != nil {
			return store.Model{}, nil, err
		}
		list = append(list, b...)
	}
	return e.pick(f, list)
}

// Waits returns what keeps a job in the queue as things stand now.
func (e *Engine) Waits(f store.Fleet, set Settings, j store.Job) ([]Wait, error) {
	_, w, err := e.waits(f, set, j)
	return w, err
}
