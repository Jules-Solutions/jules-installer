CREATE TABLE IF NOT EXISTS write_back_queue (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    idempotency_key TEXT UNIQUE NOT NULL,
    target_service  TEXT NOT NULL,
    endpoint        TEXT NOT NULL,
    method          TEXT NOT NULL,
    body            BLOB,
    queued_at       TEXT NOT NULL,
    last_error      TEXT
);
