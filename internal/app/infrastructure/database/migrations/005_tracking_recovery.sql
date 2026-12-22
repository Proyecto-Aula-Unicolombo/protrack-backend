ALTER TABLE tracking_sessions ADD COLUMN last_seen_at timestamptz,
    ADD COLUMN delivered_at timestamptz;

-- Only a completed delivery can open the bounded historical import window.
-- Cancellation, reassignment, suspension and explicit revocation never do.
CREATE OR REPLACE FUNCTION revoke_gps() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='orders' THEN
   IF NEW.status='entregado' AND OLD.status IN ('en camino','incidente')
      AND NEW.iddriver=OLD.iddriver AND NEW.tenant_id=OLD.tenant_id THEN
     UPDATE tracking_sessions SET delivered_at=clock_timestamp(), revoked_at=clock_timestamp()
       WHERE order_id=OLD.id AND driver_id=OLD.iddriver AND revoked_at IS NULL;
   ELSE
     UPDATE tracking_sessions SET revoked_at=COALESCE(revoked_at,now()), delivered_at=NULL
       WHERE order_id=OLD.id AND (revoked_at IS NULL OR delivered_at IS NOT NULL);
   END IF;
 ELSIF TG_TABLE_NAME='tenants' THEN
   UPDATE tracking_sessions SET revoked_at=COALESCE(revoked_at,now()), delivered_at=NULL
     WHERE tenant_id=OLD.id AND (revoked_at IS NULL OR delivered_at IS NOT NULL);
 ELSIF TG_TABLE_NAME='drivers' THEN
   UPDATE tracking_sessions SET revoked_at=COALESCE(revoked_at,now()), delivered_at=NULL
     WHERE driver_id=OLD.id AND (revoked_at IS NULL OR delivered_at IS NOT NULL);
 ELSE
   UPDATE tracking_sessions SET revoked_at=COALESCE(revoked_at,now()), delivered_at=NULL
     WHERE user_id=OLD.id AND (revoked_at IS NULL OR delivered_at IS NOT NULL);
 END IF;
 RETURN NEW;
END; $$;
DROP TRIGGER gps_order ON orders;
CREATE TRIGGER gps_order AFTER UPDATE OF status,iddriver,tenant_id ON orders FOR EACH ROW
 WHEN ((NEW.status IS DISTINCT FROM OLD.status AND NEW.status NOT IN ('en camino','incidente'))
       OR OLD.iddriver IS DISTINCT FROM NEW.iddriver OR NEW.tenant_id IS DISTINCT FROM OLD.tenant_id)
 EXECUTE FUNCTION revoke_gps();
CREATE TRIGGER gps_driver AFTER UPDATE OF is_active,iduser,tenant_id ON drivers FOR EACH ROW
 WHEN (NEW.is_active IS NOT TRUE OR OLD.iduser IS DISTINCT FROM NEW.iduser OR NEW.tenant_id IS DISTINCT FROM OLD.tenant_id)
 EXECUTE FUNCTION revoke_gps();
