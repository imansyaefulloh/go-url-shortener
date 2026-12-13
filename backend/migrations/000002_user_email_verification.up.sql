ALTER TABLE users ADD COLUMN verified_at TIMESTAMPTZ NULL;
UPDATE users SET verified_at = created_at WHERE verified_at IS NULL;
