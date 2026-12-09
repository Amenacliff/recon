-- +goose Up

-- Live updates for the web app: every change a person would see (matches,
-- flags, agent runs, document status, queued jobs) sends a NOTIFY on
-- recon_events with the user it belongs to. The API LISTENs and streams them
-- to that user's browser (internal/events).
--
-- The payload names only the user and the table, never row ids, so a
-- transaction that touches 40 rows sends one notification: Postgres drops
-- identical payloads within a transaction. Clients refetch what changed.
--
-- +goose StatementBegin
CREATE FUNCTION notify_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    uid uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        uid := OLD.user_id;
        IF TG_TABLE_NAME = 'jobs' AND uid IS NULL THEN
            SELECT user_id INTO uid FROM documents WHERE id = OLD.document_id;
        END IF;
    ELSE
        uid := NEW.user_id;
        IF TG_TABLE_NAME = 'jobs' AND uid IS NULL THEN
            SELECT user_id INTO uid FROM documents WHERE id = NEW.document_id;
        END IF;
    END IF;
    IF uid IS NOT NULL THEN
        PERFORM pg_notify('recon_events',
            json_build_object('user_id', uid, 'type', TG_TABLE_NAME)::text);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER matches_notify AFTER INSERT OR UPDATE OR DELETE ON matches
    FOR EACH ROW EXECUTE FUNCTION notify_change();
CREATE TRIGGER document_flags_notify AFTER INSERT OR UPDATE OR DELETE ON document_flags
    FOR EACH ROW EXECUTE FUNCTION notify_change();
CREATE TRIGGER recon_runs_notify AFTER INSERT OR UPDATE OR DELETE ON recon_runs
    FOR EACH ROW EXECUTE FUNCTION notify_change();
CREATE TRIGGER documents_notify AFTER INSERT OR DELETE OR UPDATE OF status, doc_type ON documents
    FOR EACH ROW EXECUTE FUNCTION notify_change();
-- Not on heartbeats: only when a job is queued, rescheduled, starts or ends.
CREATE TRIGGER jobs_notify AFTER INSERT OR DELETE OR UPDATE OF status, run_after ON jobs
    FOR EACH ROW EXECUTE FUNCTION notify_change();

-- +goose Down
DROP TRIGGER jobs_notify ON jobs;
DROP TRIGGER documents_notify ON documents;
DROP TRIGGER recon_runs_notify ON recon_runs;
DROP TRIGGER document_flags_notify ON document_flags;
DROP TRIGGER matches_notify ON matches;
DROP FUNCTION notify_change();
