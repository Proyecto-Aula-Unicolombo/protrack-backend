CREATE TABLE tracking_sessions (
 id uuid PRIMARY KEY, tenant_id bigint NOT NULL REFERENCES tenants(id),
 order_id bigint NOT NULL REFERENCES orders(id), driver_id bigint NOT NULL REFERENCES drivers(id),
 user_id bigint NOT NULL REFERENCES users(id), token_hash text NOT NULL UNIQUE,
 started_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL, revoked_at timestamptz
);
CREATE UNIQUE INDEX active_driver_session ON tracking_sessions(tenant_id,driver_id) WHERE revoked_at IS NULL;
CREATE INDEX tracking_session_order ON tracking_sessions(order_id);
ALTER TABLE tracks ADD COLUMN session_id uuid REFERENCES tracking_sessions(id), ADD COLUMN point_id uuid;
CREATE UNIQUE INDEX tracking_point_id ON tracks(session_id,point_id);
CREATE INDEX tracking_latest ON tracks(tenant_id,idorder,recorded_at DESC,id DESC);
CREATE FUNCTION revoke_gps() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='orders' THEN
 UPDATE tracking_sessions SET revoked_at=now() WHERE order_id=OLD.id AND revoked_at IS NULL;
 ELSIF TG_TABLE_NAME='tenants' THEN
 UPDATE tracking_sessions SET revoked_at=now() WHERE tenant_id=OLD.id AND revoked_at IS NULL;
 ELSE
 UPDATE tracking_sessions SET revoked_at=now() WHERE user_id=OLD.id AND revoked_at IS NULL;
 END IF;
 RETURN NEW;
END; $$;
CREATE TRIGGER gps_order AFTER UPDATE OF status,iddriver ON orders FOR EACH ROW
 WHEN (NEW.status NOT IN ('en camino','incidente') OR OLD.iddriver IS DISTINCT FROM NEW.iddriver) EXECUTE FUNCTION revoke_gps();
CREATE TRIGGER gps_tenant AFTER UPDATE OF is_active ON tenants FOR EACH ROW WHEN (NEW.is_active IS NOT TRUE) EXECUTE FUNCTION revoke_gps();
CREATE TRIGGER gps_user AFTER UPDATE OF is_active,role ON users FOR EACH ROW WHEN (NEW.is_active IS NOT TRUE OR NEW.role <> 'driver') EXECUTE FUNCTION revoke_gps();
