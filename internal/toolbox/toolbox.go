// Package toolbox runs the commands a fleet's captain writes. They are one
// codebase in TypeScript, published as a whole.
package toolbox

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/MoeForge/moejs"

	"github.com/saltbo/midwatch/internal/script"
	"github.com/saltbo/midwatch/internal/store"
)

//go:embed sdk.ts
var sdk string

//go:embed template
var template embed.FS

const maxSize = 1 << 20

// Arg is an argument of a command.
type Arg struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Summary  string   `json:"summary"`
	Required bool     `json:"required"`
	Values   []string `json:"values"`
}

// Command is what a command says of itself.
type Command struct {
	Name    string `json:"name"` // "pr land"
	Summary string `json:"summary"`
	Returns string `json:"returns"`
	Args    []Arg  `json:"args"`
	Run     bool   `json:"run"`
}

// Usage is how the command is called.
func (c Command) Usage() string {
	var b strings.Builder
	b.WriteString("mw " + c.Name)
	for _, a := range c.Args {
		s := "<" + a.Name + ">"
		if a.Type == "bool" {
			s = "--" + a.Name
		}
		if !a.Required {
			s = "[" + s + "]"
		}
		b.WriteString(" " + s)
	}
	return b.String()
}

// Help tells all about the command.
func (c Command) Help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n%s\n", c.Usage(), c.Summary)
	for _, a := range c.Args {
		kind := a.Type
		if a.Type == "enum" {
			kind = strings.Join(a.Values, "|")
		}
		fmt.Fprintf(&b, "  %s (%s)  %s\n", a.Name, kind, a.Summary)
	}
	fmt.Fprintf(&b, "Returns %s\n", c.Returns)
	return b.String()
}

// Files are the sources of a toolbox, by their path in it.
type Files map[string]string

// Make lays out a new toolbox in dir, and refreshes what belongs to Midwatch
// in one that is there.
func Make(dir string) error {
	for _, d := range []string{"commands", "lib", "tests"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return err
		}
	}
	for _, name := range []string{"README.md", "types.json"} {
		file := filepath.Join(dir, name)
		if _, err := os.Stat(file); err == nil {
			continue
		}
		b, err := template.ReadFile("template/" + name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, b, 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "midwatch.ts"), []byte(sdk), 0o600)
}

// Read collects a toolbox from dir.
func Read(dir string) (Files, error) {
	files, size := Files{}, 0
	take := func(name string) error {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if size += len(b); size > maxSize {
			return errors.New("the toolbox is larger than 1 MB")
		}
		files[filepath.ToSlash(name)] = string(b)
		return nil
	}
	for _, part := range []string{"commands", "lib", "tests"} {
		err := filepath.WalkDir(filepath.Join(dir, part), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil || d.IsDir() {
				return err
			}
			if filepath.Ext(p) != ".ts" {
				return fmt.Errorf("%s: a toolbox holds TypeScript only", rel)
			}
			return take(rel)
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if err := take("types.json"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return files, nil
}

// Write puts the files of a published version back in dir, in place of what
// is there.
func Write(dir string, files Files) error {
	for _, part := range []string{"commands", "lib", "tests"} {
		if err := os.RemoveAll(filepath.Join(dir, part)); err != nil {
			return err
		}
	}
	for name, text := range files {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%s lies outside the toolbox", name)
		}
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return Make(dir)
}

// Box is a toolbox that can run.
type Box struct {
	Commands []Command
	Types    map[string]store.Type
	mod      *moejs.Module
	tests    *moejs.Module
}

var wordPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Load compiles a toolbox and reads what its commands say of themselves.
// Nothing of it runs but the top level of its modules.
func Load(ctx context.Context, files Files, reserved []string) (*Box, error) {
	b := &Box{Types: map[string]store.Type{}}
	if text := files["types.json"]; strings.TrimSpace(text) != "" {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b.Types); err != nil {
			return nil, fmt.Errorf("types.json: %w", err)
		}
		for name, t := range b.Types {
			if !strings.HasPrefix(name, "own/") {
				return nil, fmt.Errorf("types.json: %s: a fleet's own types are called own/…", name)
			}
			if err := store.CheckType(name, t); err != nil {
				return nil, fmt.Errorf("types.json: %w", err)
			}
		}
	}
	var names, imports, tests []string
	for _, file := range slices.Sorted(maps.Keys(files)) {
		switch {
		case strings.HasPrefix(file, "commands/"):
			words := strings.Split(strings.TrimSuffix(strings.TrimPrefix(file, "commands/"), ".ts"), "/")
			for _, w := range words {
				if !wordPattern.MatchString(w) {
					return nil, fmt.Errorf("%s: a command's name is lower case letters, digits and -", file)
				}
			}
			if slices.Contains(reserved, words[0]) {
				return nil, fmt.Errorf("%s: `mw %s` is Midwatch's own", file, words[0])
			}
			names = append(names, strings.Join(words, " "))
			imports = append(imports, file)
		case strings.HasPrefix(file, "tests/"):
			tests = append(tests, file)
		}
	}
	var src strings.Builder
	for i, f := range imports {
		fmt.Fprintf(&src, "import c%d from %q;\n", i, "./"+f)
	}
	src.WriteString("const all: Record<string, any> = {")
	for i, n := range names {
		fmt.Fprintf(&src, "%q: c%d, ", n, i)
	}
	src.WriteString(`};
export const describe = () => Object.entries(all).map(([name, c]) => ({
  name, summary: c?.summary, returns: c?.returns, run: typeof c?.run === "function",
  args: Object.entries(c?.args ?? {}).map(([name, a]: any) => ({ name, ...a })),
}));
export const run = async ({ name, args }: any) => {
  const out = await all[name].run(args);
  return { text: typeof out === "string" ? out : out === undefined ? "done" : JSON.stringify(out, null, 2) };
};
`)
	var err error
	if b.mod, err = link("main.ts", src.String(), files); err != nil {
		return nil, err
	}
	src.Reset()
	for _, f := range tests {
		fmt.Fprintf(&src, "import %q;\n", "./"+f)
	}
	src.WriteString("export { runTests } from \"midwatch\";\n")
	if b.tests, err = link("tests.ts", src.String(), files); err != nil {
		return nil, err
	}
	if err := script.Call(ctx, b.mod, "describe", nil, sealed, &b.Commands); err != nil {
		return nil, err
	}
	var errs []error
	for _, c := range b.Commands {
		errs = append(errs, c.check())
	}
	return b, errors.Join(errs...)
}

func (c Command) check() error {
	bad := func(format string, a ...any) error { return fmt.Errorf("mw "+c.Name+": "+format, a...) }
	switch {
	case !c.Run:
		return bad("the file has no `export default command({ … run() { … } })`")
	case strings.TrimSpace(c.Summary) == "" || strings.Contains(c.Summary, "\n"):
		return bad("summary is one line that says what it gets done")
	case strings.TrimSpace(c.Returns) == "":
		return bad("returns says what comes back")
	}
	optional := false
	for _, a := range c.Args {
		switch {
		case !slices.Contains([]string{"string", "int", "number", "bool", "enum"}, a.Type):
			return bad("argument %s has the type %q; it is string, int, number, bool or enum", a.Name, a.Type)
		case a.Type == "enum" && len(a.Values) == 0:
			return bad("argument %s names no values", a.Name)
		case a.Summary == "":
			return bad("argument %s has no summary", a.Name)
		case a.Required && optional:
			return bad("argument %s is required, and comes after one that is not", a.Name)
		}
		optional = optional || !a.Required
	}
	return nil
}

func link(name, src string, files Files) (*moejs.Module, error) {
	entry, err := moejs.CompileTS(name, src)
	if err != nil {
		return nil, err
	}
	mods := map[string]*moejs.Module{}
	return moejs.Link(entry, func(from moejs.Referrer, spec string) (*moejs.Module, error) {
		file, text := "midwatch", sdk
		if spec != "midwatch" {
			if !strings.HasPrefix(spec, ".") {
				return nil, fmt.Errorf("%q is not there: a toolbox can import \"midwatch\" and its own files", spec)
			}
			file = path.Join(path.Dir(from.Name()), spec)
			if path.Ext(file) != ".ts" {
				file += ".ts"
			}
			var ok bool
			if text, ok = files[file]; !ok {
				return nil, fmt.Errorf("%s is not there", file)
			}
		}
		if m, ok := mods[file]; ok {
			return m, nil
		}
		m, err := moejs.CompileTS(file, text)
		mods[file] = m
		return m, err
	})
}

// sealed is the world of a toolbox that is not in use: there is none.
var sealed = script.Host{Funcs: func() map[string]func(json.RawMessage) (any, error) {
	out := map[string]func(json.RawMessage) (any, error){}
	for _, n := range []string{"sh", "read", "write", "mw", "get", "list", "put", "context"} {
		out[n] = func(json.RawMessage) (any, error) {
			return nil, fmt.Errorf("%s reaches the real world here. In a test, answer it with fake({ … }); outside of run(), do not call it", n)
		}
	}
	return out
}()}

// Test runs the tests and returns how many there are, or what failed.
func (b *Box) Test(ctx context.Context) (n int, err error) {
	var res []string
	if err := script.Call(ctx, b.tests, "runTests", nil, sealed, &res); err != nil {
		return 0, fmt.Errorf("tests: %w", err)
	}
	n, _ = strconv.Atoi(res[0])
	if len(res) > 1 {
		return n, fmt.Errorf("%d of %d tests failed:\n- %s", len(res)-1, n, strings.Join(res[1:], "\n- "))
	}
	return n, nil
}

// Find returns the command that argv begins with, and the rest of argv.
func (b *Box) Find(argv []string) (Command, []string, bool) {
	for n := len(argv); n > 0; n-- {
		name := strings.Join(argv[:n], " ")
		for _, c := range b.Commands {
			if c.Name == name {
				return c, argv[n:], true
			}
		}
	}
	return Command{}, nil, false
}

// Parse reads the arguments of a command.
func (c Command) Parse(argv []string) (map[string]any, error) {
	out := map[string]any{}
	set := func(a Arg, v string) error {
		var x any = v
		var err error
		switch a.Type {
		case "int":
			x, err = strconv.ParseInt(strings.TrimPrefix(v, "#"), 10, 64)
		case "number":
			x, err = strconv.ParseFloat(v, 64)
		case "bool":
			x, err = strconv.ParseBool(v)
		case "enum":
			if !slices.Contains(a.Values, v) {
				return fmt.Errorf("%s is one of %s, and not %q", a.Name, strings.Join(a.Values, ", "), v)
			}
		}
		if err != nil {
			return fmt.Errorf("%s wants a value of type %s, and got %q", a.Name, a.Type, v)
		}
		out[a.Name] = x
		return nil
	}
	byName := func(name string) (Arg, bool) {
		for _, a := range c.Args {
			if a.Name == name {
				return a, true
			}
		}
		return Arg{}, false
	}
	usage := func(err error) error { return fmt.Errorf("%w\n%s", err, c.Help()) }
	next := 0
	for i := 0; i < len(argv); i++ {
		if name, ok := strings.CutPrefix(argv[i], "--"); ok {
			name, val, given := strings.Cut(name, "=")
			a, ok := byName(name)
			switch {
			case !ok:
				return nil, usage(fmt.Errorf("there is no argument --%s", name))
			case given:
			case a.Type == "bool":
				val = "true"
			case i+1 == len(argv):
				return nil, usage(fmt.Errorf("--%s has no value", name))
			default:
				i++
				val = argv[i]
			}
			if err := set(a, val); err != nil {
				return nil, usage(err)
			}
			continue
		}
		for next < len(c.Args) && (out[c.Args[next].Name] != nil || c.Args[next].Type == "bool") {
			next++
		}
		if next == len(c.Args) {
			return nil, usage(fmt.Errorf("%q is one argument too many", argv[i]))
		}
		if err := set(c.Args[next], argv[i]); err != nil {
			return nil, usage(err)
		}
	}
	for _, a := range c.Args {
		if a.Required && out[a.Name] == nil {
			return nil, usage(fmt.Errorf("%s is missing", a.Name))
		}
	}
	return out, nil
}

// Core answers what a command asks of Midwatch: mw, get, list, put, context.
type Core func(op string, args json.RawMessage) (json.RawMessage, error)

// Run runs a command in dir with the rights of this process.
func (b *Box) Run(ctx context.Context, c Command, args map[string]any, dir string, core Core) (string, error) {
	h := script.Host{Client: http.DefaultClient, Funcs: map[string]func(json.RawMessage) (any, error){
		"sh": func(in json.RawMessage) (any, error) { return shell(ctx, dir, in) },
		"read": func(in json.RawMessage) (any, error) {
			var p string
			if err := json.Unmarshal(in, &p); err != nil {
				return nil, err
			}
			text, err := os.ReadFile(within(dir, p))
			return string(text), err
		},
		"write": func(in json.RawMessage) (any, error) {
			var a struct{ Path, Text string }
			if err := json.Unmarshal(in, &a); err != nil {
				return nil, err
			}
			return nil, os.WriteFile(within(dir, a.Path), []byte(a.Text), 0o644)
		},
	}}
	for _, op := range []string{"mw", "get", "list", "put", "context"} {
		h.Funcs[op] = func(in json.RawMessage) (any, error) { return core(op, in) }
	}
	var out struct{ Text string }
	err := script.Call(ctx, b.mod, "run", map[string]any{"name": c.Name, "args": args}, h, &out)
	return out.Text, err
}

func within(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

func shell(ctx context.Context, dir string, in json.RawMessage) (any, error) {
	var a struct{ Command, Cwd, Stdin string }
	if err := json.Unmarshal(in, &a); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", a.Command)
	cmd.Dir, cmd.Stdin = within(dir, a.Cwd), strings.NewReader(a.Stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	return map[string]any{"code": cmd.ProcessState.ExitCode(), "stdout": strings.TrimSuffix(out.String(), "\n"), "stderr": strings.TrimSuffix(errb.String(), "\n")}, nil
}
