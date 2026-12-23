package toolbox

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var files = Files{
	"lib/gh.ts": `import { sh, quote } from "midwatch";
export const checks = (n: number): string => sh("echo passed " + quote(n)).stdout;`,
	"commands/pr/state.ts": `import { command, objects, context } from "midwatch";
import { checks } from "../../lib/gh";
export default command({
  summary: "Say where a pull request stands.",
  args: { number: { type: "int", required: true, summary: "the pull request" }, how: { type: "enum", values: ["short", "long"], summary: "how much" }, all: { type: "bool", summary: "everything" } },
  returns: "one line",
  async run({ number, how, all }) { return [checks(number), how, all, context().kind, objects.get("own/x", 1)?.data.n].join(" "); },
});`,
	"commands/count.ts": `import { command } from "midwatch";
export default command({ summary: "Count.", returns: "numbers", run: () => [1, 2] });`,
	"tests/pr.ts": `import { test, fake, equal } from "midwatch";
import state from "../commands/pr/state";
test("it reads the checks", async () => {
  fake({ sh: (c) => c.includes("'7'") ? "passed" : { code: 1 }, objects: { "own/x 1": { n: 3 } } });
  equal(await state.run({ number: 7 }), "passed   crew 3");
});`,
	"types.json": `{"own/x": {"fields": {"n": {"type": "int"}}}}`,
}

func with(name, text string) Files {
	out := maps.Clone(files)
	out[name] = text
	return out
}

func TestToolbox(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, files); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil || !maps.Equal(got, files) {
		t.Fatalf("read back %v, %v", got, err)
	}
	b, err := Load(t.Context(), got, []string{"mail"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := b.Test(t.Context()); err != nil || n != 1 {
		t.Fatalf("%d tests, %v", n, err)
	}
	c, rest, ok := b.Find([]string{"pr", "state", "#12", "--all", "--how", "long"})
	if !ok {
		t.Fatalf("commands = %+v", b.Commands)
	}
	args, err := c.Parse(rest)
	if err != nil {
		t.Fatal(err)
	}
	core := func(op string, _ json.RawMessage) (json.RawMessage, error) {
		if op == "context" {
			return json.RawMessage(`{"kind":"office"}`), nil
		}
		return json.RawMessage(`{"data":{"n":5}}`), nil
	}
	if out, err := b.Run(t.Context(), c, args, dir, core); err != nil || out != "passed 12 long true office 5" {
		t.Fatalf("out = %q, %v", out, err)
	}
	c, _, _ = b.Find([]string{"count"})
	if out, err := b.Run(t.Context(), c, nil, dir, core); err != nil || out != "[\n  1,\n  2\n]" {
		t.Fatalf("out = %q, %v", out, err)
	}
}

func TestParseRefuses(t *testing.T) {
	b, err := Load(t.Context(), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _, _ := b.Find([]string{"pr", "state"})
	for argv, want := range map[string]string{
		"": "number is missing", "x": "wants a value of type int", "1 medium": "one of short, long", "1 short more": "one argument too many", "1 --colour red": "no argument --colour",
	} {
		if _, err := c.Parse(strings.Fields(argv)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", argv, err, want)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	for want, f := range map[string]Files{
		"Midwatch's own":          with("commands/mail.ts", files["commands/count.ts"]),
		"summary is one line":     with("commands/a.ts", `import { command } from "midwatch"; export default command({ summary: "", returns: "x", run() {} });`),
		"has no `export default":  with("commands/a.ts", `export default {};`),
		"lib/none.ts is not":      with("commands/a.ts", `import "../lib/none"; export default {};`),
		"own files":               with("commands/a.ts", `import "lodash"; export default {};`),
		"reaches the real world":  with("commands/a.ts", `import { sh } from "midwatch"; sh("ls"); export default {};`),
		"there is no type \"int4": with("types.json", `{"own/x": {"fields": {"n": {"type": "int4"}}}}`),
		"called own/":             with("types.json", `{"github/x": {"fields": {}}}`),
	} {
		if _, err := Load(t.Context(), f, []string{"mail"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	b, err := Load(t.Context(), with("tests/bad.ts", `import { test, sh } from "midwatch"; test("real", () => { sh("rm x"); });`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := b.Test(t.Context()); err == nil || n != 2 || !strings.Contains(err.Error(), "1 of 2 tests failed") {
		t.Errorf("%d, %v", n, err)
	}
}

func TestMakeKeepsWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	if err := Make(dir); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(dir, "types.json")
	if err := os.WriteFile(own, []byte(files["types.json"]), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Make(dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(own); string(b) != files["types.json"] {
		t.Fatal("a captain's file was replaced")
	}
}
