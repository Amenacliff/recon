-- +goose Up
-- What each extraction run cost, so models and prompts can be compared on
-- price and speed as well as accuracy.
ALTER TABLE extractions
    ADD COLUMN input_tokens  integer,
    ADD COLUMN output_tokens integer,
    ADD COLUMN cost_usd      numeric(12, 6),  -- estimate from the price table at run time
    ADD COLUMN latency_ms    integer;

-- Re-running the same model + prompt version on a document replaces its result.
CREATE UNIQUE INDEX extractions_run_key ON extractions (document_id, model, prompt_version);

-- +goose Down
DROP INDEX extractions_run_key;
ALTER TABLE extractions
    DROP COLUMN latency_ms,
    DROP COLUMN cost_usd,
    DROP COLUMN output_tokens,
    DROP COLUMN input_tokens;
