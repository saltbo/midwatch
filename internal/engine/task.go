package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// dispatch starts queued tasks while the fleet has hands and quota for them.
func (e *Engine) dispatch(ctx context.Context, fleetID int64) error {
	e.sends.Lock()
	defer e.sends.Unlock()
	f, err := store.Get[store.Fleet](e.Store, fleetID)
	if err != nil {
		return err
	}
	running, err := store.Find[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? AND status = ?", fleetID, store.Work, store.SessionRunning)
	if err != nil {
		return err
	}
	queued, err := store.Find[store.Task](e.Store, `WHERE status = ? AND project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND paused = 0) ORDER BY priority DESC, id`, store.TaskQueued, fleetID)
	if err != nil {
		return err
	}
	for _, t := range queued {
		if len(running) >= f.Tactics.MaxParallel {
			return e.waiting(&t, fmt.Sprintf(say(f, "Waits for a free agent: %d of %d are at work", "等前面的做完：%d/%d 个智能体在忙"), len(running), f.Tactics.MaxParallel))
		}
		m, err := e.pick(f, store.Work, f.Tactics.WorkOrder, "")
		if errors.Is(err, errNoRoom) {
			return e.waiting(&t, err.Error())
		}
		if err != nil {
			return err
		}
		var started bool
		if err := e.hold(ctx, taskKey(t.ID), func() error {
			// It may have been cancelled since.
			if t, err = store.Get[store.Task](e.Store, t.ID); err != nil || t.Status != store.TaskQueued {
				return err
			}
			started = true
			return e.startWork(ctx, t, m)
		}); err != nil {
			t.Status = store.TaskBlocked
			return errors.Join(err, e.block(&t, say(f, "It could not be started: ", "没能开工：")+err.Error()))
		}
		if started {
			running = append(running, store.Session{})
		}
	}
	return nil
}

func (e *Engine) waiting(t *store.Task, why string) error {
	if t.Note == why {
		return nil
	}
	t.Note = why
	return store.Update(e.Store, t, "note")
}

func (e *Engine) startWork(ctx context.Context, t store.Task, m store.Model) error {
	c, err := e.context(t.ProjectID)
	if err != nil {
		return err
	}
	r, err := store.Get[store.Repo](e.Store, t.RepoID)
	if err != nil {
		return err
	}
	if err := e.sync(ctx, &r); err != nil {
		return err
	}
	s, err := e.open(ctx, store.Session{FleetID: c.fleet.ID, ProjectID: c.project.ID, TaskID: t.ID, Kind: store.Work}, runtime.Spec{
		Dir: r.Path, Base: "origin/" + r.Trunk, Title: fmt.Sprintf("%s #%d: %s", c.project.Name, t.ID, t.Title), Prompt: c.workPrompt(t, r), Model: m,
	})
	if err != nil {
		return err
	}
	t.WorkSession, t.Branch = s.ID, fmt.Sprintf("midwatch/%d-%s", t.ID, slug(t.Title))
	return e.move(&t, store.TaskWorking, "")
}

// slug makes a short branch name of a title, from what of it is ASCII.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	return or(strings.Trim(b.String(), "-"), "change")
}

func (e *Engine) move(t *store.Task, status, note string) error {
	t.Status, t.Note, t.Updated, t.Checked = status, note, store.Now(), ""
	return store.Update(e.Store, t)
}

// block stops a task until the captain or the user says how it goes on.
func (e *Engine) block(t *store.Task, why string) error {
	c, err := e.context(t.ProjectID)
	if err != nil {
		return err
	}
	if err := e.move(t, store.TaskBlocked, why); err != nil {
		return err
	}
	return e.tell(c.fleet.ID, fmt.Sprintf("%s: task %d (%s) stopped and waits for you: %s", c.project.Name, t.ID, t.Title, why))
}

// stepTask carries a task one step on.
func (e *Engine) stepTask(ctx context.Context, id int64) error {
	t, err := store.Get[store.Task](e.Store, id)
	if err != nil {
		return err
	}
	c, err := e.context(t.ProjectID)
	if err != nil {
		return err
	}
	r, err := store.Get[store.Repo](e.Store, t.RepoID)
	if err != nil {
		return err
	}
	switch t.Status {
	case store.TaskWorking:
		return e.stepWork(ctx, c, r, t)
	case store.TaskReviewing:
		return e.stepReview(ctx, c, r, t)
	case store.TaskChecking, store.TaskApproval:
		return e.stepPull(ctx, c, r, t)
	case store.TaskVerifying:
		return e.stepVerify(ctx, c, r, t)
	}
	return nil
}

func (e *Engine) stepWork(ctx context.Context, c projectContext, r store.Repo, t store.Task) error {
	s, err := store.Get[store.Session](e.Store, t.WorkSession)
	if err != nil {
		return err
	}
	var a struct {
		Status   string `json:"status"`
		Title    string `json:"pr_title"`
		Body     string `json:"pr_body"`
		Summary  string `json:"summary"`
		Question string `json:"question"`
		Notes    string `json:"notes"`
	}
	st, ok, err := e.look(ctx, &s, func(reply string) error {
		if err := runtime.Answer(reply, &a); err != nil {
			return err
		}
		switch {
		case a.Status == "ready" && a.Title != "" && a.Body != "" && a.Summary != "":
			return nil
		case a.Status == "nothing" && a.Summary != "":
			return nil
		case a.Status == "blocked" && a.Question != "":
			return nil
		}
		return errors.New(`"status" must be "ready" with "pr_title", "pr_body" and "summary", "nothing" with a "summary", or "blocked" with a "question"`)
	})
	if errors.Is(err, errGaveUp) {
		return e.block(&t, err.Error())
	}
	if err != nil {
		return err
	}
	if st.Workdir != "" && st.Workdir != t.Workdir {
		t.Workdir = st.Workdir
		if err := store.Update(e.Store, &t, "workdir"); err != nil {
			return err
		}
	}
	if !ok {
		note, limit := t.Note, say(c.fleet, "Waiting out a limit: ", "碰到额度限制，等它过去：")
		asks := say(c.fleet, "The agent asks something in its session", "智能体在它的会话里等人回答")
		if note == asks || strings.HasPrefix(note, limit) {
			note = "" // unless it still holds
		}
		if st.Status == runtime.NeedsInput {
			note = asks
		} else if s.Error != "" && s.Ended != "" {
			note = limit + clip(s.Error, 200)
		}
		return e.waiting(&t, note)
	}
	if a.Status == "blocked" {
		return e.block(&t, a.Question)
	}
	if a.Status == "nothing" {
		return e.block(&t, say(c.fleet, "The agent found nothing to change: ", "智能体认为没有什么要改的：")+a.Summary)
	}
	head, problem, err := e.delivered(ctx, t.Workdir, r.Trunk)
	if err != nil {
		return err
	}
	if problem != "" {
		return e.rework(ctx, t, "You reported the task ready, but "+problem)
	}
	if _, err := e.Git.run(ctx, t.Workdir, "push", "-q", "--no-verify", "--force", "origin", "HEAD:refs/heads/"+t.Branch); err != nil {
		return err
	}
	reviewed := head == t.Reviewed // CI had to run again, and the code is the same
	if !reviewed {
		t.Summary = a.Summary
	}
	if t.PR == 0 {
		body := a.Body
		if n := numberOf(t.Origin); n > 0 {
			// "Refs" and not "Closes": the issue closes once the change is seen working.
			body += fmt.Sprintf("\n\nRefs #%d", n)
		}
		var pr struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		}
		if err := e.Forge.Do(ctx, "create_pull", map[string]any{"repo": r.Slug, "branch": t.Branch, "trunk": r.Trunk, "title": a.Title, "body": body}, &pr); err != nil {
			return err
		}
		t.PR, t.PRURL = pr.Number, pr.URL
	}
	t.Head = head
	if a.Notes != "" {
		if err := e.tell(c.fleet.ID, fmt.Sprintf("%s: while working on task %d, the agent noticed: %s", c.project.Name, t.ID, a.Notes)); err != nil {
			return err
		}
	}
	if reviewed {
		return e.move(&t, store.TaskChecking, "")
	}
	return e.move(&t, store.TaskReviewing, "")
}

// rework sends a task back to the session that built it, which knows why it
// did what it did.
func (e *Engine) rework(ctx context.Context, t store.Task, why string) error {
	c, err := e.context(t.ProjectID)
	if err != nil {
		return err
	}
	if t.Rounds >= c.fleet.Tactics.MaxRounds {
		return e.block(&t, fmt.Sprintf(say(c.fleet, "It was sent back %d times and still does not hold. The last reason: %s", "返工了 %d 次还是不行。最近一次的原因：%s"), t.Rounds, why))
	}
	return e.continueWork(ctx, t, why)
}

func (e *Engine) continueWork(ctx context.Context, t store.Task, why string) error {
	s, err := store.Get[store.Session](e.Store, t.WorkSession)
	if err != nil {
		return err
	}
	if err := e.send(ctx, &s, why+"\n\nCommit what you change, and end your reply with the JSON object as before. It describes the whole change against the trunk, for someone who has seen none of the earlier rounds."); err != nil {
		return err
	}
	t.Rounds++
	return e.move(&t, store.TaskWorking, clip(why, 300))
}

func (e *Engine) stepReview(ctx context.Context, c projectContext, r store.Repo, t store.Task) error {
	s, err := store.One[store.Session](e.Store, "WHERE task_id = ? AND kind = ? AND status = ?", t.ID, store.Review, store.SessionRunning)
	if errors.Is(err, store.ErrNotFound) {
		work, err := store.Get[store.Session](e.Store, t.WorkSession)
		if err != nil {
			return err
		}
		// Another provider sees what the author's own would overlook.
		m, err := e.pick(c.fleet, store.Review, c.fleet.Tactics.ReviewOrder, work.Provider)
		if errors.Is(err, errNoRoom) {
			return e.waiting(&t, err.Error())
		}
		if err != nil {
			return err
		}
		if err := e.sync(ctx, &r); err != nil {
			return err
		}
		if _, err := e.open(ctx, store.Session{FleetID: c.fleet.ID, ProjectID: c.project.ID, TaskID: t.ID, Kind: store.Review}, runtime.Spec{
			Dir: r.Path, Base: t.Head, Title: fmt.Sprintf("Review #%d: %s", t.ID, t.Title), Prompt: c.reviewPrompt(t, r), Model: m,
		}); err != nil {
			return err
		}
		return e.waiting(&t, "")
	}
	if err != nil {
		return err
	}
	var a struct {
		Verdict  string   `json:"verdict"`
		Summary  string   `json:"summary"`
		Findings []string `json:"findings"`
	}
	_, ok, err := e.look(ctx, &s, func(reply string) error {
		if err := runtime.Answer(reply, &a); err != nil {
			return err
		}
		if a.Verdict == "accept" && len(a.Findings) == 0 || a.Verdict == "reject" && len(a.Findings) > 0 {
			return nil
		}
		return errors.New(`"verdict" must be "accept" without findings, or "reject" with them`)
	})
	if errors.Is(err, errGaveUp) {
		return e.block(&t, say(c.fleet, "Its review could not be finished: ", "审查没能做完：")+err.Error())
	}
	if err != nil || !ok {
		return err
	}
	if err := e.finish(ctx, s); err != nil {
		return err
	}
	if a.Verdict == "reject" {
		return e.rework(ctx, t, "A reviewer read your change and found:\n\n- "+strings.Join(a.Findings, "\n- ")+"\n\nFix what is right. Where a finding is wrong, leave the code and say why in \"pr_body\".")
	}
	t.Reviewed = t.Head
	t.Summary = strings.TrimSpace(t.Summary) + "\n\n" + say(c.fleet, "**Review:** ", "**审查：**") + a.Summary
	return e.move(&t, store.TaskChecking, "")
}

type pull struct {
	State    string `json:"state"`
	Head     string `json:"head"`
	Conflict bool   `json:"conflict"`
	Checks   struct {
		State  string   `json:"state"`
		Failed []string `json:"failed"`
		Total  int      `json:"total"`
	} `json:"checks"`
	Objections []struct {
		ID     int64  `json:"id"`
		Author string `json:"author"`
		Body   string `json:"body"`
	} `json:"objections"`
}

// stepPull watches a reviewed pull request until it can be merged, and merges
// it once that is allowed.
func (e *Engine) stepPull(ctx context.Context, c projectContext, r store.Repo, t store.Task) error {
	ask, err := store.One[store.Approval](e.Store, "WHERE task_id = ? AND kind = ? ORDER BY id DESC", t.ID, store.ApproveMerge)
	asked := err == nil && t.Status == store.TaskApproval
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	decided := asked && ask.Status != store.Pending
	if !decided && store.Since(t.Checked) < pullEvery {
		return nil
	}
	var p pull
	if err := e.Forge.Do(ctx, "pull", map[string]any{"repo": r.Slug, "number": t.PR}, &p); err != nil {
		return err
	}
	t.Checked = store.Now()
	if err := store.Update(e.Store, &t, "checked"); err != nil {
		return err
	}
	// withdraw takes back a question that no longer has the same answer.
	withdraw := func() error {
		if asked && ask.Status == store.Pending {
			ask.Status, ask.Answer, ask.Decided = store.Rejected, "withdrawn: the pull request changed", store.Now()
			return store.Update(e.Store, &ask, "status", "answer", "decided")
		}
		return nil
	}
	switch {
	case p.State == "merged":
		return errors.Join(withdraw(), e.move(&t, store.TaskVerifying, ""))
	case p.State == "closed":
		return errors.Join(withdraw(), e.cancel(ctx, t, say(c.fleet, "Its pull request was closed", "它的 PR 被关闭了")))
	case p.Head != t.Head:
		// Someone added commits: what was reviewed is not what is there.
		if _, err := e.Git.run(ctx, t.Workdir, "fetch", "-q", "origin", t.Branch); err != nil {
			return err
		}
		if _, err := e.Git.run(ctx, t.Workdir, "reset", "-q", "--hard", p.Head); err != nil {
			return err
		}
		t.Head = p.Head
		return errors.Join(withdraw(), e.move(&t, store.TaskReviewing, say(c.fleet, "Someone pushed to the pull request", "有人往 PR 里推了新提交，重新审查")))
	case p.Conflict:
		return errors.Join(withdraw(), e.rework(ctx, t, fmt.Sprintf("The trunk moved on and your branch conflicts with it. Run `git fetch origin` and rebase onto origin/%s, keeping both sides' intent, and test again.", r.Trunk)))
	case p.Checks.State == "failed":
		return errors.Join(withdraw(), e.rework(ctx, t, "CI failed on your branch:\n- "+strings.Join(p.Checks.Failed, "\n- ")+"\n\nRead the logs, with `gh run view --log-failed` where they are GitHub Actions. If it broke outside the code, such as a machine that never came, run it again with `gh run rerun --failed` and report \"ready\" without a new commit. If something else in the project is the cause, say what, as \"blocked\"."))
	}
	for _, o := range p.Objections {
		key := fmt.Sprintf("objection/%d", o.ID)
		if e.Store.Setting(key) != "" {
			continue
		}
		if err := e.Store.SetSetting(key, store.Now()); err != nil {
			return err
		}
		return errors.Join(withdraw(), e.rework(ctx, t, fmt.Sprintf("%s asks for changes on your pull request:\n\n<report>\n%s\n</report>\n\nRead the comments on the code with `gh api repos/%s/pulls/%d/comments`. %s", o.Author, o.Body, r.Slug, t.PR, untrusted)))
	}
	// Right after a push there are no checks yet, which is not the same as
	// a repository that has none.
	if p.Checks.State == "pending" || p.Checks.Total == 0 && store.Since(t.Updated) < 2*time.Minute {
		return nil
	}

	switch {
	case decided && ask.Status == store.Approved, c.project.Policy.Merge == store.Auto && p.Checks.Total > 0:
		if err := e.Forge.Do(ctx, "merge", map[string]any{"repo": r.Slug, "number": t.PR, "head": t.Reviewed, "branch": t.Branch}, nil); err != nil {
			return e.block(&t, say(c.fleet, "It could not be merged: ", "没能合并：")+err.Error())
		}
		return e.move(&t, store.TaskVerifying, "")
	case decided && ask.Answer != "":
		return e.continueWork(ctx, t, "The project's owner looked at your change and wants something else:\n\n"+ask.Answer)
	case decided:
		if err := e.Forge.Do(ctx, "close_pull", map[string]any{"repo": r.Slug, "number": t.PR, "branch": t.Branch}, nil); err != nil {
			return err
		}
		return e.cancel(ctx, t, say(c.fleet, "You rejected it", "你拒绝了它"))
	case asked:
		return nil
	}
	detail := t.Summary + "\n\n" + fmt.Sprintf(say(c.fleet, "**CI:** %d checks passed.", "**CI：** %d 项检查全部通过。"), p.Checks.Total)
	if p.Checks.Total == 0 {
		detail = t.Summary + "\n\n" + say(c.fleet, "**CI:** nothing checked this change. The repository runs no checks on pull requests.", "**CI：** 没有任何检查跑过这个改动，这个仓库没有给 PR 配 CI。")
	}
	if err := store.Insert(e.Store, &store.Approval{
		ProjectID: t.ProjectID, TaskID: t.ID, Kind: store.ApproveMerge, Title: t.Title, Detail: detail, URL: t.PRURL,
		Payload: map[string]any{"head": t.Head}, Status: store.Pending, Created: store.Now(),
	}); err != nil {
		return err
	}
	return e.move(&t, store.TaskApproval, "")
}

func (e *Engine) stepVerify(ctx context.Context, c projectContext, r store.Repo, t store.Task) error {
	s, err := store.One[store.Session](e.Store, "WHERE task_id = ? AND kind = ? AND status = ?", t.ID, store.Verify, store.SessionRunning)
	if errors.Is(err, store.ErrNotFound) {
		m, err := e.pick(c.fleet, store.Verify, []string{"claude", "codex"}, "")
		if errors.Is(err, errNoRoom) {
			return e.waiting(&t, err.Error())
		}
		if err != nil {
			return err
		}
		if err := e.sync(ctx, &r); err != nil {
			return err
		}
		if _, err := e.open(ctx, store.Session{FleetID: c.fleet.ID, ProjectID: c.project.ID, TaskID: t.ID, Kind: store.Verify}, runtime.Spec{
			Dir: r.Path, Base: "origin/" + r.Trunk, Title: fmt.Sprintf("Verify #%d: %s", t.ID, t.Title), Prompt: c.verifyPrompt(t, r), Model: m,
		}); err != nil {
			return err
		}
		return e.waiting(&t, "")
	}
	if err != nil {
		return err
	}
	var a struct {
		Verdict  string `json:"verdict"`
		Evidence string `json:"evidence"`
		Report   string `json:"report"`
	}
	_, ok, err := e.look(ctx, &s, func(reply string) error {
		if err := runtime.Answer(reply, &a); err != nil {
			return err
		}
		if (a.Verdict != "working" && a.Verdict != "broken" && a.Verdict != "unclear") || a.Evidence == "" || a.Verdict == "working" && a.Report == "" {
			return errors.New(`"verdict" must be "working", "broken" or "unclear", with "evidence", and with "report" when it is working`)
		}
		return nil
	})
	if errors.Is(err, errGaveUp) {
		return e.block(&t, say(c.fleet, "It is merged, and could not be checked: ", "已经合并，但没能验证：")+err.Error())
	}
	if err != nil || !ok {
		return err
	}
	if err := e.finish(ctx, s); err != nil {
		return err
	}
	switch a.Verdict {
	case "unclear":
		return e.block(&t, say(c.fleet, "It is merged, and whether it works could not be seen: ", "已经合并，但看不出是否真的好了：")+a.Evidence)
	case "broken":
		fix := store.Task{
			ProjectID: t.ProjectID, RepoID: t.RepoID, Kind: "bug", Origin: t.Origin, Priority: 3, Status: store.TaskQueued,
			Title:   say(c.fleet, "Repair: ", "修复：") + t.Title,
			Brief:   fmt.Sprintf("%s was merged and does not work for users:\n\n%s\n\nFind out why and fix it, or revert it when that is the faster way to a working product. What it was meant to do:\n\n%s", t.PRURL, a.Evidence, t.Brief),
			Created: store.Now(), Updated: store.Now(),
		}
		if err := store.Insert(e.Store, &fix); err != nil {
			return err
		}
		if err := e.tell(c.fleet.ID, fmt.Sprintf("%s: %s was merged and is broken: %s\nTask %d repairs it.", c.project.Name, t.PRURL, a.Evidence, fix.ID)); err != nil {
			return err
		}
		return e.end(ctx, t, store.TaskDone, fmt.Sprintf(say(c.fleet, "Merged, but broken; task %d repairs it", "合并后发现有问题，由任务 %d 修复"), fix.ID))
	}
	return e.Accept(ctx, c, r, t, a.Evidence, a.Report)
}

// Accept ends a task that was seen working, and tells whoever reported it.
func (e *Engine) Accept(ctx context.Context, c projectContext, r store.Repo, t store.Task, evidence, report string) error {
	if err := e.end(ctx, t, store.TaskDone, evidence); err != nil {
		return err
	}
	if err := e.Forge.Do(ctx, "comment", map[string]any{"repo": r.Slug, "number": t.PR, "body": "Checked after the merge: " + report}, nil); err != nil {
		return err
	}
	ev, err := store.One[store.Event](e.Store, "WHERE project_id = ? AND key = ? AND kind = 'issue'", t.ProjectID, t.Origin)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	payload := map[string]any{"repo": r.Slug, "number": numberOf(ev.Key), "body": fmt.Sprintf("Fixed in %s, and checked after the merge: %s", t.PRURL, report), "close": true, "reason": "completed"}
	if c.project.Policy.Reply == store.Auto {
		return e.publish(ctx, payload)
	}
	return store.Insert(e.Store, &store.Approval{
		ProjectID: t.ProjectID, Kind: store.ApproveReply, Title: say(c.fleet, "Reply on and close ", "回复并关闭 ") + ev.Title, Detail: payload["body"].(string), URL: ev.URL,
		Payload: payload, Status: store.Pending, Created: store.Now(),
	})
}

func (e *Engine) cancel(ctx context.Context, t store.Task, why string) error {
	return e.end(ctx, t, store.TaskCancelled, why)
}

// end closes a task and the sessions it still has.
func (e *Engine) end(ctx context.Context, t store.Task, status, note string) error {
	sessions, err := store.Find[store.Session](e.Store, "WHERE task_id = ? AND status IN (?, ?)", t.ID, store.SessionRunning, store.SessionIdle)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		r, err := e.runtimeOf(s)
		if err != nil {
			return err
		}
		if s.Status == store.SessionRunning {
			if err := r.Stop(ctx, s.Ref); err != nil {
				e.Log.Warn("stop a session", "session", s.ID, "err", err)
			}
		}
		if err := e.finish(ctx, s); err != nil {
			e.Log.Warn("clean up after a session", "session", s.ID, "err", err)
		}
	}
	return e.move(&t, status, note)
}
