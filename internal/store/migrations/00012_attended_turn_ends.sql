-- +goose Up
CREATE INDEX turns_attended_start ON turns(started_at, ended_at) WHERE attended = 1 AND ended_at IS NOT NULL;
CREATE INDEX turns_attended_session_end ON turns(session_id, ended_at, started_at) WHERE attended = 1 AND ended_at IS NOT NULL;

-- +goose Down
DROP INDEX turns_attended_session_end;
DROP INDEX turns_attended_start;
