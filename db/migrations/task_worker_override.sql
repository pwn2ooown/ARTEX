-- Per-task concurrent worker count. NULL = use the global `workers` setting.
-- Existing tasks keep NULL (the global default) until an operator sets a value.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS worker_override INTEGER
    CHECK (worker_override IS NULL OR worker_override > 0);
