-- +goose Up
ALTER TABLE members ADD COLUMN username TEXT;
ALTER TABLE member_invites ADD COLUMN username TEXT;

-- +goose Down
ALTER TABLE member_invites DROP COLUMN IF EXISTS username;
ALTER TABLE members DROP COLUMN IF EXISTS username;
