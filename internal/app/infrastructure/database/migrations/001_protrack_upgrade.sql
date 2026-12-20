-- Idempotent upgrade migration from legacy ProTrack v0 schema to full B2B2C + H1-H4 schema.
CREATE EXTENSION IF NOT EXISTS postgis;

-- Drop legacy destructive triggers that mutated orders.idvehicle = NULL and wrote mismatched statuses
DROP TRIGGER IF EXISTS trigger_check_order_completion ON packages;
DROP FUNCTION IF EXISTS check_order_completion();
DROP TRIGGER IF EXISTS trigger_update_status_order_and_package ON tracks;
DROP FUNCTION IF EXISTS update_status_order_and_package();

-- Normalize any legacy inconsistent order/package statuses
UPDATE orders SET status = 'entregado' WHERE status IN ('completada', 'finalizada', 'Entregado');
UPDATE orders SET status = 'cancelado' WHERE status IN ('cancelada', 'Cancelado');
UPDATE orders SET status = 'incidente' WHERE status IN ('parcialmente_completada');
UPDATE packages SET status = 'asignado' WHERE status = 'asignaddo';

-- Multi-tenant base
CREATE TABLE IF NOT EXISTS tenants (
    id SERIAL PRIMARY KEY,
    name VARCHAR(150) NOT NULL,
    slug VARCHAR(80) NOT NULL UNIQUE,
    plan VARCHAR(30) NOT NULL DEFAULT 'enterprise',
    monthly_package_limit INTEGER NOT NULL DEFAULT 100000,
    max_drivers INTEGER NOT NULL DEFAULT 500,
    api_rate_limit INTEGER NOT NULL DEFAULT 120,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO tenants (id, name, slug, plan)
VALUES (1, 'ProTrack Colombia', 'protrack-colombia', 'enterprise')
ON CONFLICT (id) DO NOTHING;

-- Extend existing tables idempotently
ALTER TABLE users ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE users ALTER COLUMN role TYPE VARCHAR(20);
ALTER TABLE users ADD COLUMN IF NOT EXISTS is_active BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE users ADD COLUMN IF NOT EXISTS fcm_token TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;
ALTER TABLE users ADD COLUMN IF NOT EXISTS updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE drivers ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE drivers ADD COLUMN IF NOT EXISTS created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;
ALTER TABLE drivers ADD COLUMN IF NOT EXISTS updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS capacity_kg DECIMAL(10,2) NOT NULL DEFAULT 500.00;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS is_active BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;
ALTER TABLE vehicles ADD COLUMN IF NOT EXISTS updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE senders ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE senders ADD COLUMN IF NOT EXISTS api_key_prefix VARCHAR(24);
ALTER TABLE senders ADD COLUMN IF NOT EXISTS webhook_url TEXT;
ALTER TABLE senders ADD COLUMN IF NOT EXISTS webhook_secret VARCHAR(255);
ALTER TABLE senders ADD COLUMN IF NOT EXISTS user_id INTEGER;
ALTER TABLE senders ADD COLUMN IF NOT EXISTS plan_tier VARCHAR(30) NOT NULL DEFAULT 'standard';
ALTER TABLE senders ADD COLUMN IF NOT EXISTS api_key_rotated_at TIMESTAMP;
ALTER TABLE senders ADD COLUMN IF NOT EXISTS created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;
ALTER TABLE senders ADD COLUMN IF NOT EXISTS updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE receivers ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE receivers ADD COLUMN IF NOT EXISTS whatsapp_opt_in BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE receivers ADD COLUMN IF NOT EXISTS sms_opt_in BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE receivers ADD COLUMN IF NOT EXISTS created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE comercialinformations ADD COLUMN IF NOT EXISTS payment_reference VARCHAR(120);
ALTER TABLE comercialinformations ADD COLUMN IF NOT EXISTS payment_gateway VARCHAR(40);
ALTER TABLE comercialinformations ADD COLUMN IF NOT EXISTS paid_at TIMESTAMP;
ALTER TABLE comercialinformations ADD COLUMN IF NOT EXISTS currency VARCHAR(10) NOT NULL DEFAULT 'COP';

ALTER TABLE addresspackages ADD COLUMN IF NOT EXISTS origin_lat DOUBLE PRECISION;
ALTER TABLE addresspackages ADD COLUMN IF NOT EXISTS origin_lng DOUBLE PRECISION;
ALTER TABLE addresspackages ADD COLUMN IF NOT EXISTS destination_lat DOUBLE PRECISION;
ALTER TABLE addresspackages ADD COLUMN IF NOT EXISTS destination_lng DOUBLE PRECISION;

ALTER TABLE orders ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS started_at TIMESTAMP;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS completed_at TIMESTAMP;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS estimated_delivery_at TIMESTAMP;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS estimated_distance_km DECIMAL(10,2);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS estimated_duration_min INTEGER;

ALTER TABLE packages ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE packages ADD COLUMN IF NOT EXISTS priority VARCHAR(20) NOT NULL DEFAULT 'normal';
ALTER TABLE packages ADD COLUMN IF NOT EXISTS estimated_delivery_at TIMESTAMP;
ALTER TABLE packages ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMP;
ALTER TABLE packages ADD COLUMN IF NOT EXISTS external_source VARCHAR(40);
ALTER TABLE packages ADD COLUMN IF NOT EXISTS external_order_id VARCHAR(120);

ALTER TABLE informationdeliveries ADD COLUMN IF NOT EXISTS evidence_hash VARCHAR(64);
ALTER TABLE informationdeliveries ADD COLUMN IF NOT EXISTS delivered_lat DOUBLE PRECISION;
ALTER TABLE informationdeliveries ADD COLUMN IF NOT EXISTS delivered_lng DOUBLE PRECISION;
ALTER TABLE informationdeliveries ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP;

ALTER TABLE tracks ADD COLUMN IF NOT EXISTS recorded_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP;
ALTER TABLE tracks ADD COLUMN IF NOT EXISTS accuracy_m DOUBLE PRECISION;
ALTER TABLE tracks ADD COLUMN IF NOT EXISTS speed_kmh DOUBLE PRECISION;
ALTER TABLE tracks ADD COLUMN IF NOT EXISTS heading DOUBLE PRECISION;
ALTER TABLE tracks ADD COLUMN IF NOT EXISTS is_simulated BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE deliverystops ADD COLUMN IF NOT EXISTS priority INTEGER NOT NULL DEFAULT 1;
ALTER TABLE deliverystops ADD COLUMN IF NOT EXISTS idpackage INTEGER;

-- New operational and Horizons 1-4 tables
CREATE TABLE IF NOT EXISTS incidents (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    idorder INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    idpackage INTEGER REFERENCES packages(id) ON DELETE SET NULL,
    iddriver INTEGER REFERENCES drivers(id) ON DELETE SET NULL,
    idstop INTEGER REFERENCES deliverystops(id) ON DELETE SET NULL,
    category VARCHAR(50) NOT NULL DEFAULT 'other',
    severity VARCHAR(20) NOT NULL DEFAULT 'medium',
    status VARCHAR(20) NOT NULL DEFAULT 'abierto',
    description TEXT NOT NULL,
    evidence_url TEXT,
    evidence_hash VARCHAR(64),
    latitude DOUBLE PRECISION,
    longitude DOUBLE PRECISION,
    resolution_notes TEXT,
    resolved_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
    resolved_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGSERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    actor_type VARCHAR(20) NOT NULL,
    actor_id INTEGER,
    actor_role VARCHAR(30),
    action VARCHAR(80) NOT NULL,
    entity_type VARCHAR(50) NOT NULL,
    entity_id VARCHAR(80),
    ip_address VARCHAR(64),
    user_agent TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    id BIGSERIAL PRIMARY KEY,
    key VARCHAR(128) NOT NULL UNIQUE,
    scope VARCHAR(64) NOT NULL,
    request_hash VARCHAR(64),
    response_status INTEGER NOT NULL,
    response_body JSONB NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at TIMESTAMP NOT NULL DEFAULT (CURRENT_TIMESTAMP + INTERVAL '48 hours')
);

CREATE TABLE IF NOT EXISTS outbox_events (
    id BIGSERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    event_type VARCHAR(80) NOT NULL,
    routing_key VARCHAR(120) NOT NULL,
    payload JSONB NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    last_error TEXT,
    next_retry_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    published_at TIMESTAMP
);

CREATE TABLE IF NOT EXISTS notification_logs (
    id BIGSERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    channel VARCHAR(20) NOT NULL,
    recipient VARCHAR(200) NOT NULL,
    subject VARCHAR(255),
    body TEXT,
    status VARCHAR(20) NOT NULL DEFAULT 'sent',
    provider_message_id VARCHAR(150),
    error_message TEXT,
    entity_type VARCHAR(50),
    entity_id VARCHAR(80),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS invoices (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    sender_id INTEGER NOT NULL REFERENCES senders(id),
    invoice_number VARCHAR(60) NOT NULL UNIQUE,
    period_start TIMESTAMP NOT NULL,
    period_end TIMESTAMP NOT NULL,
    total_packages INTEGER NOT NULL DEFAULT 0,
    subtotal DECIMAL(14,2) NOT NULL DEFAULT 0,
    tax DECIMAL(14,2) NOT NULL DEFAULT 0,
    total_amount DECIMAL(14,2) NOT NULL DEFAULT 0,
    currency VARCHAR(10) NOT NULL DEFAULT 'COP',
    status VARCHAR(20) NOT NULL DEFAULT 'issued',
    checkout_url TEXT,
    paid_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS payment_transactions (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    invoice_id INTEGER REFERENCES invoices(id) ON DELETE SET NULL,
    package_id INTEGER REFERENCES packages(id) ON DELETE SET NULL,
    gateway VARCHAR(40) NOT NULL,
    external_ref VARCHAR(150),
    amount DECIMAL(14,2) NOT NULL,
    currency VARCHAR(10) NOT NULL DEFAULT 'COP',
    status VARCHAR(30) NOT NULL DEFAULT 'pending',
    raw_payload JSONB DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ecommerce_integrations (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    sender_id INTEGER NOT NULL REFERENCES senders(id) ON DELETE CASCADE,
    platform VARCHAR(30) NOT NULL,
    store_url TEXT NOT NULL,
    webhook_secret VARCHAR(255) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_incidents_tenant_status ON incidents(tenant_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_tenant_created ON audit_logs(tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_events(status, next_retry_at) WHERE status IN ('pending', 'failed');
CREATE INDEX IF NOT EXISTS idx_tracks_order_recorded ON tracks(idorder, recorded_at DESC);
