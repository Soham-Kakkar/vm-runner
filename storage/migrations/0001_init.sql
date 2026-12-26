-- First schema: every table the store uses.

-- Times are Unix nanoseconds in UTC, so they sort and compare exactly.
-- vm_config columns hold a ctf.VMConfig as JSON.

CREATE TABLE users (
    username      TEXT PRIMARY KEY,
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL DEFAULT '',
    external_id   TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL
);

CREATE UNIQUE INDEX users_external_id ON users (external_id) WHERE external_id <> '';

CREATE TABLE ctfs (
    id         TEXT PRIMARY KEY,
    title      TEXT NOT NULL DEFAULT '',
    owner_id   TEXT NOT NULL DEFAULT '',
    maker      TEXT NOT NULL DEFAULT '',
    visibility TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT '',
    start_time INTEGER,
    end_time   INTEGER,
    vm_config  TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE challenges (
    ctf_id      TEXT NOT NULL REFERENCES ctfs (id) ON DELETE CASCADE,
    id          TEXT NOT NULL,
    position    INTEGER NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    image_id    TEXT NOT NULL DEFAULT '',
    validator   TEXT NOT NULL DEFAULT '',
    flag        TEXT NOT NULL DEFAULT '',
    template    TEXT NOT NULL DEFAULT '',
    question_no INTEGER NOT NULL DEFAULT 0,
    vm_config   TEXT NOT NULL DEFAULT '{}',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (ctf_id, id)
);

CREATE INDEX challenges_by_id ON challenges (id);

-- The engine saves each live session as one JSON snapshot.
CREATE TABLE sessions (
    id       TEXT PRIMARY KEY,
    snapshot TEXT NOT NULL
);

CREATE TABLE telemetry (
    seq          INTEGER PRIMARY KEY,
    id           TEXT NOT NULL UNIQUE,
    ctf_id       TEXT NOT NULL,
    session_id   TEXT NOT NULL DEFAULT '',
    challenge_id TEXT NOT NULL DEFAULT '',
    username     TEXT NOT NULL DEFAULT '',
    last_command TEXT NOT NULL DEFAULT '',
    is_correct   BOOLEAN NOT NULL DEFAULT FALSE,
    awarded      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at   INTEGER NOT NULL
);

CREATE INDEX telemetry_by_ctf ON telemetry (ctf_id, seq);

-- One row per user and question: the source of truth for scores.
CREATE TABLE solves (
    ctf_id       TEXT NOT NULL,
    username     TEXT NOT NULL,
    challenge_id TEXT NOT NULL,
    solved_at    INTEGER NOT NULL,
    PRIMARY KEY (ctf_id, username, challenge_id)
);
