-- +goose Up
ALTER TABLE repos ADD COLUMN main_root TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repos DROP COLUMN main_root;
