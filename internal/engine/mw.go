package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// loadTimeout is how long a toolbox may take to load and test.
const loadTimeout = 2 * time.Minute

// Caller is who runs mw: a session, or the owner, whose session is zero.
type Caller struct {
	Fleet   store.Fleet
	Session store.Session
}

const owner = "owner"

// Kind is owner, or the kind of the session.
func (c Caller) Kind() string { return or(c.Session.Kind, owner) }

func (c Caller) actor() store.Actor {
	name := map[string]string{owner: owner, store.Chat: "captain", store.Office: "captain", store.Crew: "crew"}[c.Kind()]
	return store.Actor{Name: name, Session: c.Session.ID}
}

// scope is what the caller sees. A crew member sees its own project alone.
func (c Caller) scope() store.Scope {
	return store.Scope{Fleet: c.Fleet.ID, Project: c.Session.ProjectID}
}

// Reply answers a run of mw: with a text, or with the fleet's toolbox, whose
// command the caller's side then runs where the caller is.
type Reply struct {
	Text  string `json:"text"`
	Tools *Tools `json:"tools,omitempty"`
}

// call is one run of a verb.
type call struct {
	Caller
	e     *Engine
	ctx   context.Context
	args  []string
	opts  map[string][]string
	stdin string
	dir   string
}

func (c *call) opt(name string) string {
	if v := c.opts[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

// text is what the caller has to say: the arguments, or the standard input.
func (c *call) text(from int) (string, error) {
	t := strings.TrimSpace(strings.Join(c.args[min(from, len(c.args)):], " "))
	if t == "" || t == "-" {
		t = strings.TrimSpace(c.stdin)
	}
	if t == "" {
		return "", errors.New("say it in the arguments, or on the standard input")
	}
	return t, nil
}

// project is the project a verb is about: the crew's own, the one named, or
// none.
func (c *call) project() (store.Scope, error) {
	at := c.scope()
	if name := c.opt("project"); name != "" && c.Kind() != store.Crew {
		p, err := c.e.Project(c.Fleet.ID, name)
		if err != nil {
			return at, err
		}
		at.Project = p.ID
	}
	return at, nil
}

func (c *call) id(i int, what string) (int64, error) {
	if i >= len(c.args) {
		return 0, fmt.Errorf("which %s?", what)
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(c.args[i], "#"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not the number of a %s", c.args[i], what)
	}
	return n, nil
}

// verb is a command of mw.
type verb struct {
	name  string
	who   string // who may use it, from: o(wner) c(hat) f(office) w(crew)
	args  string
	about string
	opts  string // options that take a value; one ending in ! takes none
	run   func(c *call) (string, error)
}

var letters = map[string]string{owner: "o", store.Chat: "c", store.Office: "f", store.Crew: "w"}

// verbs are all of mw but a fleet's own commands. It is filled in init,
// because help lists it.
var verbs []verb

func init() {
	verbs = []verb{
		{"status", "ocfw", "", "How things stand.", "", (*call).status},
		{"list", "ocfw", "<type> [field=value …]", "List objects, such as `list github/issue state=open`. Without a type, list the types.", "project limit", (*call).list},
		{"show", "ocfw", "<type> <key> | job <id>", "Show one thing: what it is now, and what happened to it last.", "project full!", (*call).show},
		{"log", "ocfw", "<type> <key>", "Everything that happened to a thing: what, when, by whom, in which session, and why.", "project from", (*call).log},
		{"recall", "ocfw", "<words …>", "Search what is known: objects, jobs, and what was said in earlier sessions.", "project limit", (*call).recall},
		{"session list", "ocfw", "", "Earlier and running sessions.", "project limit", (*call).sessions},
		{"session read", "ocfw", "<id>", "What was said in a session.", "from last full!", (*call).session},
		{"sum", "cfw", "<type> <key> [text]", "Leave a short summary at the head of a thing with a long history, for whoever looks at it next.", "project", (*call).sum},
		{"learn", "ocfw", "<text>", "Record something later sessions need and cannot see elsewhere.", "project drop", (*call).learn},
		{"decide", "ocf", "<text>", "Record a decision. In the chat it is your owner's, unless you add --mine.", "project replaces mine!", (*call).decide},
		{"handbook", "ocfw", "[page]", "Read the handbook.", "project", (*call).handbook},
		{"handbook set", "ocf", "<page> [text]", "Write a page, new or in place of the old text. --for captain, crew, secretary or all; with --project it holds for that project alone.", "project for title why", (*call).handbookSet},
		{"handbook drop", "ocf", "<page>", "Take a page out of use.", "project why", (*call).handbookDrop},
		{"revert", "ocf", "<handbook|settings|toolbox> [page] <revision>", "Go back to an earlier revision, as `log core/handbook <page>` lists them.", "project why", (*call).revert},
		{"mail", "ocf", "", "The mail that is open.", "", (*call).mail},
		{"mail read", "cf", "<id …>", "Read mail: what changed, and how the thing stands now.", "full!", (*call).mailRead},
		{"mail done", "cf", "<id …> <outcome>", "Close mail with what came of it. What arrived since you read it stays open.", "", (*call).mailDone},
		{"mail later", "cf", "<id> <why>", "Put a mail off: you are woken for it then.", "for", (*call).mailLater},
		{"queue", "ocf", "", "The jobs that wait, run, or are stuck.", "", (*call).queue},
		{"queue add", "ocf", "<title>", "Add a job. The brief is read from the standard input.", "project accept model backup after about in first!", (*call).queueAdd},
		{"queue set", "ocf", "<id>", "Change a job that waits. A new brief is read from the standard input.", "title accept model backup after about brief!", (*call).queueSet},
		{"queue move", "ocf", "<id> first | last | before <id>", "Change the order.", "", (*call).queueMove},
		{"job tell", "ocf", "<id> <text>", "Say something to whoever does a job. A stuck job goes on with it, in the same session.", "", (*call).jobTell},
		{"job again", "ocf", "<id>", "Start a stuck job over in a new session, with another model if you name one.", "model", (*call).jobAgain},
		{"job stop", "ocf", "<id> <why>", "Give a job up, or take it out of the queue.", "", (*call).jobStop},
		{"wake", "cfw", "<why>", "Be woken: --in 30m, --at 2026-01-31T09:00:00Z, or --after '<command>', which Midwatch runs until it ends.", "in at after", (*call).wake},
		{"idle", "cf", "<why>", "Say that there is no work worth queueing, so that you are not woken for it. A new job ends it.", "", (*call).idle},
		{"say", "f", "<text>", "Write to your owner, in the chat.", "", (*call).say},
		{"chat", "cf", "", "What you and your owner said last.", "last", (*call).chat},
		{"set", "ocf", "[name=value …]", "The settings: seats, models, and when you are woken.", "why", (*call).set},
		{"models", "ocf", "", "The models at hand, how each did so far, and what you noted.", "", (*call).models},
		{"models note", "ocf", "<model> <text>", "Note what a model is good at, and what not.", "", (*call).modelNote},
		{"quota", "ocf", "", "What is left of each subscription, and of this fleet's share.", "", (*call).quota},
		{"card", "ocf", "<provider> <why>", "Use a reset card, which makes the provider's limits start again.", "", (*call).card},
		{"project add", "oc", "<name>", "Take a project into care: --connect github:owner/name, once or more.", "goal connect", (*call).projectAdd},
		{"project set", "oc", "<name>", "Change a project: --goal, --name, --pause or --resume.", "goal name pause! resume!", (*call).projectSet},
		{"project connect", "oc", "<name> <plugin:target>", "Connect something more to a project.", "", (*call).projectConnect},
		{"toolbox", "ocfw", "[command]", "The commands of this fleet, or all about one.", "", (*call).toolbox},
		{"toolbox publish", "cf", "<why>", "Test the toolbox and take it into use.", "", (*call).toolboxPublish},
		{"put", "cfw", "<own/type> <key> [json]", "Change an object of a type your toolbox declares. null takes a field away.", "project note", (*call).put},
		{"done", "w", "[text]", "Report your job as done to the end: what changed for users, and the evidence.", "", (*call).done},
		{"stuck", "w", "[text]", "Report that you cannot go on: why, what you tried, what you need.", "", (*call).stuck},
		{"suggest", "w", "<text>", "Propose something to your captain.", "", (*call).suggest},
		{"suggestion", "cf", "<id> taken | declined", "Say what became of a suggestion.", "why", (*call).suggestion},
		{"help", "ocfw", "[verb]", "This list, or more on one.", "", (*call).help},
	}
}

// most is how many arguments a verb has a use for. Those not named here put
// all that is left into a text or a list.
func (v verb) most(args []string) (int, bool) {
	if v.args == "" {
		return 0, true
	}
	switch v.name {
	case "session read", "handbook", "handbook drop", "queue set", "job again":
		return 1, true
	case "show", "log", "suggestion":
		return 2, true
	case "queue move":
		if len(args) > 1 && args[1] == "before" {
			return 3, true
		}
		return 2, true
	case "revert": // only a handbook has pages; the others may be named twice
		if len(args) > 1 && (args[0] == "handbook" || args[1] == args[0]) {
			return 3, true
		}
		return 2, true
	}
	return 0, false
}

// spare says why the arguments of a verb cannot all be taken, or nil. What
// nothing would read is refused, or its writer believes it was heard.
func spare(v verb, who Caller, argv, args []string) error {
	most, ok := v.most(args)
	if !ok || len(args) <= most {
		return nil
	}
	// A longer command that is not for this caller was meant.
	for _, x := range verbs {
		words := strings.Fields(x.name)
		if len(words) > len(strings.Fields(v.name)) && len(argv) >= len(words) && slices.Equal(argv[:len(words)], words) {
			return fmt.Errorf("there is no `mw %s` for you; see `mw help`", x.name)
		}
	}
	left := make([]string, len(args)-most)
	for i, a := range args[most:] {
		left[i] = strconv.Quote(a)
	}
	if most > 0 {
		return fmt.Errorf("too many arguments: %s is left over. Quote what has spaces. Usage: %s", strings.Join(left, " "), v.usage())
	}
	msg := fmt.Sprintf("`mw %s` takes no arguments, and got %s. Usage: %s", v.name, strings.Join(left, " "), v.usage())
	if v.name == "mail" && who.Kind() != owner && !slices.ContainsFunc(args, func(a string) bool {
		_, err := strconv.ParseInt(strings.TrimPrefix(a, "#"), 10, 64)
		return err != nil
	}) {
		msg += fmt.Sprintf("\nTo read mail: mw mail read %s", strings.ReplaceAll(strings.Join(args, " "), "#", ""))
	}
	return errors.New(msg)
}

// reserved are the first words a fleet's own commands cannot have.
func reserved() []string {
	var out []string
	for _, v := range verbs {
		out = append(out, strings.Fields(v.name)[0])
	}
	return out
}

func (v verb) usage() string {
	s := "mw " + v.name
	if v.args != "" {
		s += " " + v.args
	}
	for _, o := range strings.Fields(v.opts) {
		if n, ok := strings.CutSuffix(o, "!"); ok {
			s += " [--" + n + "]"
		} else {
			s += " [--" + o + " …]"
		}
	}
	return s
}

// MW runs mw for a caller.
func (e *Engine) MW(ctx context.Context, who Caller, argv []string, stdin, dir string) (Reply, error) {
	if len(argv) == 0 {
		argv = []string{"help"}
	}
	var v verb
	n := 0
	for _, x := range verbs {
		words := strings.Fields(x.name)
		if strings.Contains(x.who, letters[who.Kind()]) && len(argv) >= len(words) && slices.Equal(argv[:len(words)], words) && len(words) > n {
			v, n = x, len(words)
		}
	}
	if n == 0 {
		t, err := e.toolboxOf(who.Fleet.ID)
		if err != nil {
			return Reply{}, err
		}
		if t != nil && !slices.Contains(reserved(), argv[0]) {
			return Reply{Tools: t}, nil
		}
		return Reply{}, fmt.Errorf("there is no `mw %s` for you; see `mw help`", strings.Join(argv[:min(2, len(argv))], " "))
	}
	c := &call{Caller: who, e: e, ctx: ctx, opts: map[string][]string{}, stdin: stdin, dir: dir}
	known := strings.Fields(v.opts)
	for i := n; i < len(argv); i++ {
		if argv[i] == "--" { // what follows is no option, whatever it looks like
			c.args = append(c.args, argv[i+1:]...)
			break
		}
		name, ok := strings.CutPrefix(argv[i], "--")
		if !ok {
			c.args = append(c.args, argv[i])
			continue
		}
		name, val, given := strings.Cut(name, "=")
		switch {
		case slices.Contains(known, name+"!"):
			val = "yes"
		case !slices.Contains(known, name):
			return Reply{}, fmt.Errorf("there is no --%s here. %s", name, v.usage())
		case !given && i+1 == len(argv):
			return Reply{}, fmt.Errorf("--%s has no value", name)
		case !given:
			i++
			val = argv[i]
		}
		c.opts[name] = append(c.opts[name], val)
	}
	if err := spare(v, who, argv, c.args); err != nil {
		return Reply{}, err
	}
	text, err := v.run(c)
	if err != nil {
		return Reply{}, err
	}
	hints, err := e.hints(who, v.name)
	if err != nil {
		return Reply{}, err
	}
	if len(hints) > 0 {
		text = strings.TrimSpace(text) + "\n\n<hint>\n" + strings.Join(hints, "\n") + "\n</hint>"
	}
	return Reply{Text: text}, nil
}

// hints is what the caller should know now, beside what it asked for.
func (e *Engine) hints(who Caller, verb string) ([]string, error) {
	if who.Kind() == owner {
		return nil, nil
	}
	out, err := e.notices(who.Session.ID)
	if err != nil || who.Kind() != store.Office {
		return out, err
	}
	// The office works through its mail, and its session should not end with
	// free seats or things it did not see.
	unread, err := store.Find[store.Mail](e.Store, "WHERE fleet_id = ? AND state = 'open' AND read_rev < to_rev AND until <= ?", who.Fleet.ID, store.Now())
	if err != nil {
		return out, err
	}
	fresh := 0
	for _, m := range unread {
		if m.Updated > who.Session.Started {
			fresh++
		}
	}
	if fresh > 0 && verb != "mail" {
		out = append(out, fmt.Sprintf("%d mails came since you were woken.", fresh))
	}
	if strings.HasPrefix(verb, "mail done") || strings.HasPrefix(verb, "queue") {
		if len(unread) > 0 {
			out = append(out, fmt.Sprintf("%d mails are unread.", len(unread)))
		}
		set, err := e.settings(who.Fleet.ID)
		if err != nil {
			return out, err
		}
		jobs, err := store.Find[store.Job](e.Store, "WHERE status IN ('queued', 'running') AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?)", who.Fleet.ID)
		if err != nil {
			return out, err
		}
		if want := 2 * set.Seats; len(jobs) < set.Seats+set.LowWater {
			out = append(out, fmt.Sprintf("%d jobs wait or run, for %d seats. Aim at %d waiting, or say `mw idle` when nothing is worth doing.", len(jobs), set.Seats, want))
		}
	}
	return out, nil
}

func (c *call) help() (string, error) {
	var b strings.Builder
	want := strings.Join(c.args, " ")
	for _, v := range verbs {
		if !strings.Contains(v.who, letters[c.Kind()]) || want != "" && v.name != want && !strings.HasPrefix(v.name, want+" ") {
			continue
		}
		fmt.Fprintf(&b, "%s\n    %s\n", v.usage(), v.about)
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("there is no `mw %s` for you", want)
	}
	if want == "" {
		b.WriteString("\nLong texts go on the standard input: mw done <<'EOF' … EOF\n")
		if t, err := c.e.toolboxOf(c.Fleet.ID); err == nil && t != nil && len(t.Commands) > 0 {
			b.WriteString("\nThis fleet's own commands (`mw toolbox <command>` says more):\n  " + strings.Join(t.Commands, "\n  ") + "\n")
		}
	}
	return b.String(), nil
}

// Tool is what a command of a toolbox asks of the core while it runs.
func (e *Engine) Tool(ctx context.Context, who Caller, op string, raw json.RawMessage, dir string) (any, error) {
	var a struct {
		Type, Key, Note string
		Patch           map[string]any
		Args            []string
		Stdin           string
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
	}
	c := &call{Caller: who, e: e, ctx: ctx}
	switch op {
	case "mw":
		r, err := e.MW(ctx, who, a.Args, a.Stdin, dir)
		if err == nil && r.Tools != nil {
			err = errors.New("a command cannot call another: share the code in lib/")
		}
		return r.Text, err
	case "get":
		o, err := c.find(a.Type, a.Key)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return e.unfold(o)
	case "list":
		os, err := c.all(a.Type)
		if err != nil {
			return nil, err
		}
		for i := range os {
			if os[i], err = e.unfold(os[i]); err != nil {
				return nil, err
			}
		}
		return os, nil
	case "put":
		return nil, c.write(a.Type, a.Key, a.Patch, a.Note)
	case "context":
		return c.context(dir)
	}
	return nil, fmt.Errorf("there is no %q", op)
}

func (e *Engine) unfold(o store.Object) (store.Object, error) {
	t, err := e.Store.TypeOf(o.FleetID, o.Type)
	if err != nil {
		return o, err
	}
	o.Data, err = e.Store.Unfold(t.Fields, o.Data)
	return o, err
}

func (c *call) context(dir string) (any, error) {
	conns, err := store.Find[store.Connection](c.e.Store, "WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND ? IN (0, id)) ORDER BY id", c.Fleet.ID, c.Session.ProjectID)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	ps, err := store.Find[store.Project](c.e.Store, "WHERE fleet_id = ?", c.Fleet.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		names[p.ID] = p.Name
	}
	list := []map[string]any{}
	for _, x := range conns {
		list = append(list, map[string]any{"project": names[x.ProjectID], "plugin": x.Plugin, "target": x.Target, "trunk": x.Trunk, "path": x.Path, "facts": x.Facts})
	}
	return map[string]any{"kind": c.Kind(), "cwd": dir, "fleet": c.Fleet.Name, "project": names[c.Session.ProjectID], "job": c.Session.JobID, "connections": list}, nil
}

// Ran records that a command of the toolbox was used.
func (e *Engine) Ran(who Caller, r store.ToolRun) error {
	r.ID, r.FleetID, r.SessionID, r.At = 0, who.Fleet.ID, who.Session.ID, store.Now()
	r.Args, r.Error = clip(r.Args, 1000), clip(r.Error, 1000)
	return store.Insert(e.Store, &r)
}
