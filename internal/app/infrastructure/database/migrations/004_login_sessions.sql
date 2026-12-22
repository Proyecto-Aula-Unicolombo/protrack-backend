ALTER TABLE refresh_tokens ADD COLUMN login_session_id uuid NOT NULL DEFAULT gen_random_uuid();
CREATE INDEX live_login ON refresh_tokens(login_session_id,user_id) WHERE revoked_at IS NULL;
ALTER TABLE tracking_sessions ADD COLUMN login_session_id uuid;
