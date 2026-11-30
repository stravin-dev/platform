-- Persist S3/blob object key for archived job log streams (JSONL).
ALTER TABLE run.workflow_jobs
    ADD COLUMN IF NOT EXISTS log_object_key TEXT NOT NULL DEFAULT '';
