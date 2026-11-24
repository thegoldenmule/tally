-- +goose Up
CREATE INDEX turns_attended_end ON turns(ended_at, started_at) WHERE attended = 1;

-- +goose Down
DROP INDEX turns_attended_end;
