CREATE TABLE fleets (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL, goal TEXT NOT NULL DEFAULT '', language TEXT NOT NULL DEFAULT 'en',
  paused INTEGER NOT NULL DEFAULT 0, idle INTEGER NOT NULL DEFAULT 0, created TEXT NOT NULL
);
CREATE TABLE projects (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  name TEXT NOT NULL, goal TEXT NOT NULL DEFAULT '', paused INTEGER NOT NULL DEFAULT 0, created TEXT NOT NULL,
  UNIQUE (fleet_id, name)
);
-- Something outside that a plugin watches for a project.
CREATE TABLE connections (
  id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  plugin TEXT NOT NULL, target TEXT NOT NULL, facts TEXT NOT NULL DEFAULT '{}',
  clone TEXT NOT NULL DEFAULT '', trunk TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '',
  cursor TEXT NOT NULL DEFAULT '', polled TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
  UNIQUE (project_id, plugin, target)
);

-- What plugins, captains and the core keep: a document of a declared type,
-- and the log of every change to it. project_id 0 is the whole fleet.
CREATE TABLE objects (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  project_id INTEGER NOT NULL, type TEXT NOT NULL, key TEXT NOT NULL, rev INTEGER NOT NULL,
  data TEXT NOT NULL CHECK (json_valid(data)),
  head TEXT NOT NULL DEFAULT '', head_rev INTEGER NOT NULL DEFAULT 0,
  created TEXT NOT NULL, updated TEXT NOT NULL,
  UNIQUE (fleet_id, project_id, type, key)
);
CREATE TABLE log (
  id INTEGER PRIMARY KEY, object_id INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE, rev INTEGER NOT NULL,
  actor TEXT NOT NULL, session_id INTEGER NOT NULL DEFAULT 0,
  event TEXT NOT NULL DEFAULT '', payload TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
  patch TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(patch)), note TEXT NOT NULL DEFAULT '', at TEXT NOT NULL,
  UNIQUE (object_id, rev)
);
CREATE TABLE links (
  src INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE, rel TEXT NOT NULL,
  dst INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE, PRIMARY KEY (src, rel, dst)
);
CREATE INDEX links_dst ON links (dst);

-- A job is one thing to get done, from start to finish, by one crew member.
CREATE TABLE jobs (
  id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title TEXT NOT NULL, brief TEXT NOT NULL, acceptance TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '', backup TEXT NOT NULL DEFAULT '', connection_id INTEGER NOT NULL DEFAULT 0,
  after TEXT NOT NULL DEFAULT '[]', refs TEXT NOT NULL DEFAULT '[]', place REAL NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'waiting', 'done', 'stuck', 'cancelled')),
  note TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '', session_id INTEGER NOT NULL DEFAULT 0, rev INTEGER NOT NULL DEFAULT 0,
  created TEXT NOT NULL, started TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL
);
CREATE INDEX jobs_status ON jobs (status);

-- A mail says that something changed: a stretch of an object's log, or a
-- report of a job. There is one open mail for each.
CREATE TABLE mail (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  project_id INTEGER NOT NULL DEFAULT 0,
  object_id INTEGER REFERENCES objects(id) ON DELETE CASCADE, job_id INTEGER REFERENCES jobs(id) ON DELETE CASCADE,
  subject TEXT NOT NULL, from_rev INTEGER NOT NULL, to_rev INTEGER NOT NULL, read_rev INTEGER NOT NULL DEFAULT 0,
  judged_rev INTEGER NOT NULL DEFAULT 0, urgent INTEGER NOT NULL DEFAULT 0, why TEXT NOT NULL DEFAULT '',
  rung_rev INTEGER NOT NULL DEFAULT 0, -- what the captain was already woken for
  state TEXT NOT NULL CHECK (state IN ('open', 'done')), until TEXT NOT NULL DEFAULT '', outcome TEXT NOT NULL DEFAULT '',
  created TEXT NOT NULL, updated TEXT NOT NULL,
  CHECK ((object_id IS NULL) <> (job_id IS NULL))
);
CREATE UNIQUE INDEX mail_object ON mail (object_id) WHERE state = 'open' AND object_id IS NOT NULL;
CREATE UNIQUE INDEX mail_job ON mail (job_id) WHERE state = 'open' AND job_id IS NOT NULL;

CREATE TABLE sessions (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  project_id INTEGER NOT NULL DEFAULT 0, job_id INTEGER NOT NULL DEFAULT 0,
  kind TEXT NOT NULL CHECK (kind IN ('chat', 'office', 'crew')), token TEXT NOT NULL UNIQUE,
  runtime TEXT NOT NULL, model TEXT NOT NULL, ref TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('running', 'idle', 'ended', 'failed')),
  link TEXT NOT NULL DEFAULT '', workdir TEXT NOT NULL DEFAULT '', retries INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
  started TEXT NOT NULL, ended TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_status ON sessions (status);
-- What was said in each session, word for word, whatever its runtime forgets.
CREATE TABLE lines (
  id INTEGER PRIMARY KEY, session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  ext TEXT NOT NULL, role TEXT NOT NULL, text TEXT NOT NULL, at TEXT NOT NULL,
  UNIQUE (session_id, ext)
);
-- News for a session that runs, given with the next answer of its tool.
CREATE TABLE notices (
  id INTEGER PRIMARY KEY, session_id INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  text TEXT NOT NULL, given INTEGER NOT NULL DEFAULT 0
);
-- When a session asked to be woken: at a time, or once a command ends.
-- session_id 0 is the captain at work.
CREATE TABLE wakes (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  session_id INTEGER NOT NULL DEFAULT 0, at TEXT NOT NULL DEFAULT '', command TEXT NOT NULL DEFAULT '', dir TEXT NOT NULL DEFAULT '',
  why TEXT NOT NULL, outcome TEXT NOT NULL DEFAULT '', due INTEGER NOT NULL DEFAULT 0, done INTEGER NOT NULL DEFAULT 0, created TEXT NOT NULL
);
CREATE TABLE messages (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  ext TEXT NOT NULL DEFAULT '', role TEXT NOT NULL, text TEXT NOT NULL, sent INTEGER NOT NULL DEFAULT 0, created TEXT NOT NULL
);
CREATE UNIQUE INDEX messages_ext ON messages (fleet_id, ext) WHERE ext <> '';
CREATE TABLE tool_runs (
  id INTEGER PRIMARY KEY, fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE,
  command TEXT NOT NULL, version INTEGER NOT NULL, session_id INTEGER NOT NULL, args TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT '', ms INTEGER NOT NULL, at TEXT NOT NULL
);
CREATE TABLE accounts (
  provider TEXT PRIMARY KEY, plan TEXT NOT NULL DEFAULT '', windows TEXT NOT NULL DEFAULT '[]',
  reserve INTEGER NOT NULL DEFAULT 15, cards INTEGER NOT NULL DEFAULT 0, card_expires TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '', read TEXT NOT NULL DEFAULT ''
);
CREATE TABLE allotments (
  fleet_id INTEGER NOT NULL REFERENCES fleets(id) ON DELETE CASCADE, provider TEXT NOT NULL,
  share INTEGER NOT NULL DEFAULT 100, spent REAL NOT NULL DEFAULT 0, PRIMARY KEY (fleet_id, provider)
);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
