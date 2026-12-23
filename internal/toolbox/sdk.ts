// The module "midwatch", which a toolbox is written with.

declare const host: Record<string, (json: string) => string>;

const call = (name: string, arg: unknown): any => JSON.parse(host[name](JSON.stringify(arg ?? null)));

export type Arg = {
  type: "string" | "int" | "number" | "bool" | "enum";
  summary: string;
  required?: boolean;
  values?: string[]; // of an enum
};
export type Args = Record<string, any>;

/** A command. Its file says its name: commands/pr/land.ts is `mw pr land`. */
export interface Command {
  /** One line: what it gets done, for whoever chooses a command. */
  summary: string;
  /** Given in this order, or by name: `mw pr land 318 --method squash`. */
  args?: Record<string, Arg>;
  /** What comes back, in a line. */
  returns: string;
  /** Returns a text, or data that is printed as JSON. A thrown error fails the command. */
  run(args: Args): unknown;
}
export const command = (c: Command): Command => c;

export interface Result { code: number; stdout: string; stderr: string }
export interface ShellOptions {
  cwd?: string;
  stdin?: string;
  /** Return a failure instead of throwing it. */
  mayFail?: boolean;
}
export interface Fakes {
  sh?: (command: string, o: ShellOptions) => Partial<Result> | string;
  mw?: (args: string[], stdin: string) => string;
  objects?: Record<string, Record<string, unknown>>; // "type key" → data
  context?: Partial<Context>;
}
let fakes: Fakes | null = null;

/** Runs a shell command and returns its output, without the last line break. */
export function sh(command: string, o: ShellOptions = {}): Result {
  let r: Result;
  if (fakes?.sh) {
    const f = fakes.sh(command, o);
    r = { code: 0, stdout: "", stderr: "", ...(typeof f === "string" ? { stdout: f } : f) };
  } else {
    r = call("sh", { command, cwd: o.cwd ?? "", stdin: o.stdin ?? "" });
  }
  if (r.code !== 0 && !o.mayFail) throw new Error(`${command}: exit ${r.code}: ${(r.stderr || r.stdout).trim().slice(-2000)}`);
  return r;
}
/** Quotes a text for the shell. */
export const quote = (s: string | number): string => `'${String(s).replaceAll("'", `'\\''`)}'`;
export const read = (path: string): string => call("read", path);
export const write = (path: string, text: string): void => call("write", { path, text });
export const sleep = (ms: number): Promise<void> => new Promise((ok) => setTimeout(ok, fakes ? 0 : ms));

/** Any `mw` command, as you would type it, and what it prints. */
export const mw = (args: string[], stdin = ""): string => fakes?.mw ? fakes.mw(args, stdin) : call("mw", { args, stdin });

export interface Stored { id: number; type: string; key: string; rev: number; data: Record<string, any>; updated: string }
/** What plugins, the captain and this toolbox keep. */
export const objects = {
  get(type: string, key: string | number): Stored | null {
    if (fakes) {
      const data = fakes.objects?.[`${type} ${key}`];
      return data ? { id: 0, type, key: String(key), rev: 1, data: data as any, updated: "" } : null;
    }
    return call("get", { type, key: String(key) });
  },
  list(type: string): Stored[] {
    if (fakes) return Object.keys(fakes.objects ?? {}).filter((k) => k.startsWith(type + " ")).map((k) => objects.get(type, k.slice(type.length + 1))!);
    return call("list", { type });
  },
  /** Changes the fields given; null takes one away. Only types this toolbox declares in types.json, named own/…, can be written. */
  put(type: string, key: string | number, patch: Record<string, unknown>, note = ""): void {
    if (fakes) { (fakes.objects ??= {})[`${type} ${key}`] = { ...fakes.objects[`${type} ${key}`], ...patch }; return; }
    call("put", { type, key: String(key), patch, note });
  },
};

export interface Context {
  kind: "owner" | "chat" | "office" | "crew";
  cwd: string;
  fleet: string;
  project: string; // empty for the captain
  job: number; // 0 for the captain
  connections: { project: string; plugin: string; target: string; trunk: string; path: string; facts: Record<string, any> }[];
}
/** Who runs the command, and where. */
export function context(): Context {
  if (fakes) return { kind: "crew", cwd: "/", fleet: "", project: "", job: 0, connections: [], ...fakes.context };
  return call("context", null);
}

// Tests. Nothing real is reached in one: what a command asks of the world is
// answered by fake().
const tests: { name: string; fn: () => unknown }[] = [];
export const test = (name: string, fn: () => unknown): void => { tests.push({ name, fn }); };
export const fake = (f: Fakes): void => { fakes = f; };
export function assert(ok: unknown, message = "assertion failed"): void { if (!ok) throw new Error(message); }
export function equal(got: unknown, want: unknown): void {
  const a = JSON.stringify(got), b = JSON.stringify(want);
  if (a !== b) throw new Error(`got ${a}, want ${b}`);
}
export async function runTests(): Promise<string[]> {
  const failed: string[] = [];
  for (const t of tests) {
    fakes = {};
    try { await t.fn(); } catch (e) { failed.push(`${t.name}: ${(e as Error)?.message ?? e}`); }
  }
  return [String(tests.length), ...failed];
}
