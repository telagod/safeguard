-- Admission writes use other pool connections than the pinned owner. A new
-- owner must cross this barrier before starting recovery. One row per database.
CREATE TABLE IF NOT EXISTS dispatch_owner (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    epoch BIGINT NOT NULL CHECK (epoch > 0),
    backend_pid INTEGER NOT NULL,
    acquired_at TIMESTAMPTZ NOT NULL
);
