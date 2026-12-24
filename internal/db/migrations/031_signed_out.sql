-- Sessions that were opened before this moment have ended.
ALTER TABLE users ADD COLUMN signed_out_at timestamptz;
