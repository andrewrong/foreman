-- D-515: the latest reading of each model quota window (5h, 7d) the harness
-- reported, so the web home page and the gate still know it after a restart or
-- deploy. One row per resource (model/<harness>/<account>/<window>).
CREATE TABLE model_quota (
  resource       TEXT PRIMARY KEY,
  harness        TEXT NOT NULL,
  account        TEXT NOT NULL,
  window         TEXT NOT NULL,
  used_pct       INTEGER NOT NULL,
  resets_at      INTEGER NOT NULL DEFAULT 0, -- unix seconds, 0 unknown
  measured_at    INTEGER NOT NULL,           -- unix seconds
  status         TEXT NOT NULL DEFAULT '',
  overage_status TEXT NOT NULL DEFAULT '',
  overage_reason TEXT NOT NULL DEFAULT '',
  using_overage  INTEGER NOT NULL DEFAULT 0
) STRICT;
