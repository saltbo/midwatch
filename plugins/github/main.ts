// Watches a GitHub repository: how its issues, pull requests, trunk workflows
// and releases stand, and what people said. It judges nothing. What it reports
// again unchanged leaves no trace in the core, so it may look back freely.

const API = "https://api.github.com";

// Marks what Midwatch's agents wrote, which is news to nobody.
const MARK = "<!-- midwatch -->";

type Json = any;
interface Put {
  type: string; key: string; patch?: Json; event?: string; payload?: Json;
  mail?: string; // the subject, for what somebody should look at
}

declare const host: { known(args: string): string };
const known = (type: string, key: string): Json => JSON.parse(host.known(JSON.stringify([type, key])));

async function gh(path: string): Promise<Json> {
  const res = await fetch(API + path, { headers: { Accept: "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28" } });
  const text = await res.text();
  if (!res.ok) {
    let msg = text.slice(0, 300);
    try { msg = JSON.parse(text).message; } catch { /* not JSON */ }
    throw new Error(`GitHub ${path}: ${res.status} ${msg}`);
  }
  return JSON.parse(text);
}

const ours = (body: string | null): boolean => (body ?? "").includes(MARK);
const short = (s: string | null, n = 900): string => (s ?? "").length > n ? (s ?? "").slice(0, n) + "…" : s ?? "";
const day = (t: string | null): string | null => t || null;

export async function connect({ target }: { target: string }): Promise<Json> {
  const slug = target.trim().replace(/^https:\/\/github\.com\//, "").replace(/(\.git)?\/?$/, "");
  if (!/^[\w.-]+\/[\w.-]+$/.test(slug)) throw new Error(`"${target}" is not a repository: write it as owner/name`);
  const r = await gh(`/repos/${slug}`);
  return {
    target: r.full_name, trunk: r.default_branch, clone: `https://github.com/${r.full_name}.git`,
    facts: {
      url: r.html_url, description: r.description ?? "", private: r.private, language: r.language ?? "",
      can_push: !!r.permissions?.push,
      merge_methods: [r.allow_squash_merge && "squash", r.allow_merge_commit && "merge", r.allow_rebase_merge && "rebase"].filter(Boolean),
    },
  };
}

// What was said is news once its item is known. Of an item seen for the first
// time, only what was said since the last look is, such as a new comment on an
// issue that was closed long ago.
const news = (was: Json, cursor: string, at: string): boolean => !!was || (cursor !== "" && at >= cursor.slice(0, 19));

// talk reports the comments of an item that came after the last one known.
async function talk(repo: string, item: Json, type: string, key: string, was: Json, cursor: string): Promise<Put[]> {
  const seen = was?.last_comment ?? 0;
  if (!item.comments) return [];
  const puts: Put[] = [];
  // The oldest come first, so what is new is on the last pages.
  for (let page = Math.ceil(item.comments / 100); page >= 1; page--) {
    const list: Json[] = await gh(`/repos/${repo}/issues/${item.number}/comments?per_page=100&page=${page}`);
    const fresh = list.filter((c) => c.id > seen);
    puts.unshift(...fresh.map((c): Put => ({
      type, key, patch: { last_comment: c.id }, event: "commented",
      payload: { author: c.user?.login ?? "ghost", standing: c.author_association, body: c.body ?? "", url: c.html_url, ours: ours(c.body) },
      mail: ours(c.body) || !news(was, cursor, c.created_at) ? undefined : `${c.user?.login ?? "ghost"} commented on #${item.number} ${short(item.title, 200)}`,
    })));
    if (fresh.length < list.length || puts.length > 200) break;
  }
  return puts;
}

async function reviews(repo: string, n: number, key: string, title: string, was: Json, cursor: string): Promise<Put[]> {
  const list: Json[] = await gh(`/repos/${repo}/pulls/${n}/reviews?per_page=100`);
  return list.filter((r) => r.id > (was?.last_review ?? 0) && r.state !== "PENDING").map((r): Put => ({
    type: "pull", key, patch: { last_review: r.id }, event: "reviewed",
    payload: { author: r.user?.login ?? "ghost", verdict: r.state, body: r.body ?? "", url: r.html_url },
    mail: ours(r.body) || !news(was, cursor, r.submitted_at) ? undefined : `${r.user?.login ?? "ghost"} reviewed #${n} ${short(title, 200)}: ${r.state.toLowerCase().replace("_", " ")}`,
  }));
}

// thread reports an issue or a pull request, and what was said since.
async function thread(repo: string, item: Json, cursor: string): Promise<Put[]> {
  const type = item.pull_request ? "pull" : "issue", key = String(item.number);
  const what = type === "pull" ? "pull request" : "issue";
  const was = known(type, key);
  const patch: Json = {
    number: item.number, title: short(item.title), author: item.user?.login ?? "ghost", standing: item.author_association,
    labels: item.labels.map((l: Json) => l.name), milestone: item.milestone?.title ?? null, body: item.body ?? "",
    url: item.html_url, opened: day(item.created_at), state: item.state,
  };
  const put: Put = { type, key, patch };
  if (type === "issue") {
    patch.reason = item.state_reason ?? null;
  } else {
    const p = await gh(`/repos/${repo}/pulls/${item.number}`);
    Object.assign(patch, { state: p.merged ? "merged" : p.state, draft: !!p.draft, ours: ours(p.body), branch: short(p.head.label), base: p.base.ref, head: p.head.sha });
  }
  const name = `#${item.number} ${short(item.title, 200)}`;
  const mine = ours(item.body);
  // In a repository just connected, what is open has nobody's answer yet; in
  // one known longer, a closed item not seen before is history.
  if (!was) {
    put.event = "opened";
    if (item.state === "open" && !mine) put.mail = cursor ? `New ${what} ${name}` : `Open ${what} ${name}`;
  } else if (was.state !== patch.state) {
    put.event = patch.state === "open" ? "reopened" : patch.state;
    if (put.event === "reopened") put.mail = `Reopened: ${name}`;
  } else if (was.title !== patch.title || was.body !== patch.body) {
    put.event = "edited";
    if (patch.state === "open" && !mine) put.mail = `Edited: ${name}`;
  } else if (type === "pull" && was.head !== patch.head) {
    put.event = "pushed";
    put.payload = { head: patch.head };
    if (patch.state === "open" && !patch.ours) put.mail = `New commits on ${name}`;
  }
  const puts = [put, ...await talk(repo, item, type, key, was, cursor)];
  if (type === "pull") puts.push(...await reviews(repo, item.number, key, item.title, was, cursor));
  return puts;
}

export async function poll({ target: repo, trunk, cursor }: { target: string; trunk: string; cursor: string }): Promise<{ puts: Put[]; cursor: string }> {
  // GitHub lists a change some time after it happened, so each look overlaps
  // the one before.
  const next = new Date(Date.now() - 600_000).toISOString();
  const since = cursor ? `state=all&since=${encodeURIComponent(cursor)}` : "state=open";
  const puts: Put[] = [];
  for (let page = 1; page <= 10; page++) {
    const items: Json[] = await gh(`/repos/${repo}/issues?${since}&sort=created&direction=asc&per_page=100&page=${page}`);
    for (const item of items) puts.push(...await thread(repo, item, cursor));
    if (items.length < 100) break;
  }

  // The latest finished run of each workflow says whether the trunk is well.
  const { workflow_runs } = await gh(`/repos/${repo}/actions/runs?branch=${encodeURIComponent(trunk)}&status=completed&exclude_pull_requests=true&per_page=50`);
  const seen = new Set<number>();
  for (const run of workflow_runs as Json[]) {
    if (seen.has(run.workflow_id) || !["success", "failure", "timed_out", "startup_failure"].includes(run.conclusion)) continue;
    seen.add(run.workflow_id);
    const key = String(run.workflow_id), was = known("workflow", key);
    const state = run.conclusion === "success" ? "passing" : "failing";
    const put: Put = {
      type: "workflow", key,
      patch: { name: short(run.name), state, run: run.id, commit: run.head_sha, commit_title: short(run.display_title), url: run.html_url },
    };
    if (state === "failing" && was?.run !== run.id) {
      put.event = "failed";
      put.payload = { run: run.id, commit: run.head_sha, trigger: run.event };
      put.mail = `${run.name} fails on ${trunk}: ${short(run.display_title, 200)}`;
    } else if (state === "passing" && was?.state === "failing") {
      put.event = "recovered";
    }
    puts.push(put);
  }

  // Drafts are passed over, so a release is first seen when it is published. It
  // is news only if that was since the last look: an older one not seen before
  // was there all along. GitHub lists by when the release was begun, not
  // published, so one that was a draft for long can be far down.
  for (const r of await gh(`/repos/${repo}/releases?per_page=30`) as Json[]) {
    if (r.draft) continue;
    const was = known("release", r.tag_name);
    const put: Put = {
      type: "release", key: r.tag_name,
      patch: { tag: r.tag_name, name: short(r.name), prerelease: r.prerelease, published: day(r.published_at), notes: r.body ?? "", url: r.html_url },
    };
    if (!was) {
      put.event = "published";
      if (!ours(r.body) && cursor !== "" && r.published_at >= cursor.slice(0, 19)) {
        const name = r.name && r.name !== r.tag_name ? `${r.tag_name} ${short(r.name, 200)}` : r.tag_name;
        put.mail = `Released: ${name}`;
      }
    }
    puts.push(put);
  }
  return { puts, cursor: next };
}
