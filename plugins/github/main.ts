// Watches a GitHub repository and acts on it. It only reports and does what it
// is asked: whether an event matters, or an action is allowed, is decided by
// Midwatch.

const API = "https://api.github.com";

// Marks what Midwatch wrote, so that it never reacts to itself.
const MARK = "<!-- midwatch -->";

type Json = any;
interface Event {
  key: string; fingerprint: string; kind: string;
  title: string; url: string; author: string; body: string;
}

async function gh(path: string, method = "GET", body?: Json, accept404 = false): Promise<Json> {
  const res = await fetch(API + path, {
    method,
    headers: { Accept: "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28", "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 404 && accept404) return null;
  const text = await res.text();
  if (!res.ok) {
    let msg = text.slice(0, 300);
    try {
      const j = JSON.parse(text);
      msg = [j.message, ...(j.errors ?? []).map((e: Json) => e.message ?? e.code)].filter(Boolean).join("; ");
    } catch { /* not JSON */ }
    throw new Error(`GitHub ${method} ${path}: ${res.status} ${msg}`);
  }
  return text ? JSON.parse(text) : null;
}

const clip = (s: string | null, n: number): string => (s ?? "").length > n ? (s ?? "").slice(0, n) + "\n…" : s ?? "";

async function thread(repo: string, item: Json): Promise<Event | null> {
  let comments: Json[] = [];
  if (item.comments > 0) {
    const page = Math.ceil(item.comments / 100);
    comments = await gh(`/repos/${repo}/issues/${item.number}/comments?per_page=100&page=${page}`);
  }
  const theirs = comments.filter((c) => !(c.body ?? "").includes(MARK));
  const last = theirs.at(-1);
  const talk = theirs.slice(-8).map((c) => `--- ${c.user?.login} (${c.author_association}) on ${c.created_at}\n${clip(c.body, 2000)}`);
  return {
    key: `${item.pull_request ? "pull" : "issue"}/${item.number}`,
    fingerprint: [item.title, item.body ?? "", last?.id ?? 0, last?.updated_at ?? ""].join("\u0000"),
    kind: item.pull_request ? "pull" : "issue",
    title: `#${item.number} ${item.title}`,
    url: item.html_url,
    author: `${item.user?.login} (${item.author_association})`,
    body: [
      `Labels: ${(item.labels ?? []).map((l: Json) => l.name).join(", ") || "none"}. Opened ${item.created_at}.`,
      clip(item.body, 6000),
      ...talk,
    ].join("\n\n"),
  };
}

export async function poll(ctx: { repo: string; trunk: string; cursor: string }): Promise<{ events: Event[]; cursor: string }> {
  const { repo, trunk } = ctx;
  // GitHub lists a change some time after it happened. Looking back is free:
  // what is already known is dropped by its fingerprint.
  const started = new Date(Date.now() - 600_000).toISOString();
  const since = ctx.cursor ? `&since=${encodeURIComponent(ctx.cursor)}` : "";
  const events: Event[] = [];

  for (let page = 1; page <= 5; page++) {
    const items: Json[] = await gh(`/repos/${repo}/issues?state=open&sort=updated&direction=desc&per_page=100&page=${page}${since}`);
    for (const item of items) {
      if ((item.body ?? "").includes(MARK) && item.pull_request) continue; // our own pull request
      const e = await thread(repo, item);
      if (e) events.push(e);
    }
    if (items.length < 100) break;
  }

  // The latest finished run of each workflow says whether the trunk is broken.
  const { workflow_runs } = await gh(`/repos/${repo}/actions/runs?branch=${encodeURIComponent(trunk)}&status=completed&exclude_pull_requests=true&per_page=50`);
  const seen = new Set<number>();
  for (const run of workflow_runs as Json[]) {
    if (seen.has(run.workflow_id)) continue;
    seen.add(run.workflow_id);
    if (run.conclusion !== "failure") continue;
    events.push({
      key: `workflow/${run.workflow_id}`,
      fingerprint: String(run.head_sha),
      kind: "ci",
      title: `${run.name} failed on ${trunk}`,
      url: run.html_url,
      author: run.actor?.login ?? "",
      body: `Run ${run.id} (${run.event}) on ${run.head_sha}: ${run.display_title}. Read it with: gh run view ${run.id} --repo ${repo} --log-failed`,
    });
  }
  return { events, cursor: started };
}

// checks is one verdict on a commit's check runs and statuses.
async function checks(repo: string, sha: string): Promise<{ state: string; failed: string[]; total: number }> {
  const failed: string[] = [];
  let pending = 0, total = 0;
  for (let page = 1; page <= 5; page++) {
    const { check_runs } = await gh(`/repos/${repo}/commits/${sha}/check-runs?filter=latest&per_page=100&page=${page}`);
    for (const c of check_runs as Json[]) {
      total++;
      if (c.status !== "completed") pending++;
      else if (!["success", "neutral", "skipped"].includes(c.conclusion)) failed.push(`${c.name}: ${c.conclusion} (${c.html_url})`);
    }
    if (check_runs.length < 100) break;
  }
  const { statuses } = await gh(`/repos/${repo}/commits/${sha}/status?per_page=100`);
  for (const s of statuses as Json[]) {
    total++;
    if (s.state === "pending") pending++;
    else if (s.state !== "success") failed.push(`${s.context}: ${s.state} (${s.target_url ?? ""})`);
  }
  return { state: failed.length ? "failed" : pending ? "pending" : "passed", failed, total };
}

const actions: Record<string, (a: Json) => Promise<Json>> = {
  async repo(a) {
    const r = await gh(`/repos/${a.repo}`);
    return { slug: r.full_name, trunk: r.default_branch, can_push: !!r.permissions?.push, private: r.private, description: r.description ?? "" };
  },
  async comment(a) {
    const c = await gh(`/repos/${a.repo}/issues/${a.number}/comments`, "POST", { body: `${a.body}\n\n${MARK}` });
    return { url: c.html_url };
  },
  async close_issue(a) {
    await gh(`/repos/${a.repo}/issues/${a.number}`, "PATCH", { state: "closed", state_reason: a.reason ?? "completed" });
    return {};
  },
  async create_pull(a) {
    const owner = a.repo.split("/")[0];
    const open: Json[] = await gh(`/repos/${a.repo}/pulls?state=open&head=${owner}:${encodeURIComponent(a.branch)}`);
    const p = open[0] ?? await gh(`/repos/${a.repo}/pulls`, "POST", { title: a.title, body: `${a.body}\n\n${MARK}`, head: a.branch, base: a.trunk });
    return { number: p.number, url: p.html_url };
  },
  async pull(a) {
    const p = await gh(`/repos/${a.repo}/pulls/${a.number}`);
    const reviews: Json[] = await gh(`/repos/${a.repo}/pulls/${a.number}/reviews?per_page=100`);
    const latest = new Map<string, Json>();
    for (const r of reviews) if (r.state === "CHANGES_REQUESTED" || r.state === "APPROVED" || r.state === "DISMISSED") latest.set(r.user?.login, r);
    const ci = await checks(a.repo, p.head.sha);
    // GitHub works out whether it conflicts after a push, and says null until
    // then. No workflow runs on a conflict, so nothing is known yet.
    if (p.mergeable === null && !p.merged && ci.state === "passed") ci.state = "pending";
    return {
      state: p.merged ? "merged" : p.state,
      head: p.head.sha,
      merge_commit: p.merge_commit_sha ?? "",
      conflict: p.mergeable === false,
      checks: ci,
      objections: [...latest.values()].filter((r) => r.state === "CHANGES_REQUESTED").map((r) => ({ id: r.id, author: r.user?.login, body: clip(r.body, 4000) })),
    };
  },
  async merge(a) {
    // The commit approved is the commit merged: GitHub refuses if the head moved.
    const r = await gh(`/repos/${a.repo}/pulls/${a.number}/merge`, "PUT", { merge_method: a.method ?? "squash", sha: a.head });
    await gh(`/repos/${a.repo}/git/refs/heads/${a.branch}`, "DELETE", undefined, true).catch(() => null);
    return { commit: r.sha };
  },
  async close_pull(a) {
    await gh(`/repos/${a.repo}/pulls/${a.number}`, "PATCH", { state: "closed" });
    // GitHub can restore it from the pull request.
    await gh(`/repos/${a.repo}/git/refs/heads/${a.branch}`, "DELETE", undefined, true).catch(() => null);
    return {};
  },
  async latest_release(a) {
    const r = await gh(`/repos/${a.repo}/releases/latest`, "GET", undefined, true);
    if (!r) return { tag: "", since: [] };
    const c = await gh(`/repos/${a.repo}/compare/${encodeURIComponent(r.tag_name)}...${encodeURIComponent(a.trunk)}`);
    return { tag: r.tag_name, published: r.published_at, since: c.commits.map((x: Json) => x.commit.message.split("\n")[0]) };
  },
  async release(a) {
    const r = await gh(`/repos/${a.repo}/releases`, "POST", { tag_name: a.tag, target_commitish: a.trunk, name: a.tag, body: a.notes });
    return { url: r.html_url };
  },
};

export async function action(a: { name: string; args: Json }): Promise<Json> {
  return await actions[a.name](a.args);
}
