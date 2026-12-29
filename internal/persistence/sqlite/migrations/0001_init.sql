-- Times are Unix nanoseconds; 0 means unset.

CREATE TABLE machines (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    key_prefix     TEXT    UNIQUE,
    key_hash       BLOB,
    created_at     INTEGER NOT NULL,
    last_used_at   INTEGER NOT NULL DEFAULT 0,
    revoked_at     INTEGER NOT NULL DEFAULT 0,
    client_version TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE sessions (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    machine_id         INTEGER NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
    harness            TEXT    NOT NULL,
    harness_session_id TEXT    NOT NULL,
    cwd                TEXT    NOT NULL,
    project            TEXT    NOT NULL,
    branch             TEXT    NOT NULL,
    model              TEXT    NOT NULL,
    state              TEXT    NOT NULL,
    state_since        INTEGER NOT NULL,
    started_at         INTEGER NOT NULL,
    last_client_at     INTEGER NOT NULL,
    main_client_at     INTEGER NOT NULL,
    last_event_at      INTEGER NOT NULL,
    last_change_at     INTEGER NOT NULL,
    ended_at           INTEGER NOT NULL,
    end_seq            INTEGER NOT NULL DEFAULT 0,
    tools              TEXT    NOT NULL,
    finished_tools     TEXT    NOT NULL,
    turn_end_client_at INTEGER NOT NULL,
    turn_ended         INTEGER NOT NULL,
    waits              TEXT    NOT NULL,
    tool_calls         INTEGER NOT NULL,
    calls_since_plan   INTEGER NOT NULL,
    background_tasks   INTEGER NOT NULL,
    reminded           INTEGER NOT NULL,
    blocked_this_turn  INTEGER NOT NULL,
    UNIQUE (machine_id, harness, harness_session_id)
);
CREATE INDEX sessions_state ON sessions (state, ended_at);
CREATE INDEX sessions_history ON sessions (end_seq);
-- Counting a machine's open sessions must not read its history.
CREATE INDEX sessions_open ON sessions (machine_id) WHERE state != 'ended';

CREATE TABLE plans (
    session_id   INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    number       INTEGER NOT NULL,
    goal         TEXT    NOT NULL,
    reason       TEXT    NOT NULL,
    revision     INTEGER NOT NULL,
    status       TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    archived_at  INTEGER NOT NULL,
    last_item    INTEGER NOT NULL,
    worked_after INTEGER NOT NULL,
    rearmed      INTEGER NOT NULL,
    PRIMARY KEY (session_id, number)
);

CREATE TABLE items (
    session_id  INTEGER NOT NULL,
    plan_number INTEGER NOT NULL,
    num         INTEGER NOT NULL,
    position    INTEGER NOT NULL,
    item_id     TEXT    NOT NULL,
    text        TEXT    NOT NULL,
    status      TEXT    NOT NULL,
    note        TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    changed_at  INTEGER NOT NULL,
    status_at   INTEGER NOT NULL,
    started_at  INTEGER NOT NULL,
    finished_at INTEGER NOT NULL,
    PRIMARY KEY (session_id, plan_number, num),
    FOREIGN KEY (session_id, plan_number) REFERENCES plans (session_id, number) ON DELETE CASCADE
);

CREATE TABLE subagents (
    session_id      INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    position        INTEGER NOT NULL,
    agent_id        TEXT    NOT NULL,
    type            TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    last_event_at   INTEGER NOT NULL,
    ended_at        INTEGER NOT NULL,
    ended_client_at INTEGER NOT NULL,
    last_client_at  INTEGER NOT NULL,
    PRIMARY KEY (session_id, agent_id)
);

CREATE TABLE events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    at         INTEGER NOT NULL,
    kind       TEXT    NOT NULL,
    data       TEXT    NOT NULL
);
CREATE INDEX events_session ON events (session_id, id);

CREATE TABLE ui_sessions (
    token_hash   BLOB    PRIMARY KEY,
    fingerprint  TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL
);

-- Browsers that have signed in before; see the login limits.
CREATE TABLE ui_devices (
    token_hash   BLOB    PRIMARY KEY,
    last_used_at INTEGER NOT NULL
);
