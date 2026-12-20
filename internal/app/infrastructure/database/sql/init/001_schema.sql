CREATE EXTENSION IF NOT EXISTS postgis;

-- ═══════════════════════════════════════════════════════════════════════════
-- PROTRACK — ESQUEMA MAESTRO UNIFICADO (B2B2C + H1 + H2 + H3 + H4 SaaS)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS tenants (
    id SERIAL PRIMARY KEY,
    name VARCHAR(150) NOT NULL,
    slug VARCHAR(80) NOT NULL UNIQUE,
    plan VARCHAR(30) NOT NULL DEFAULT 'enterprise' CHECK (plan IN ('starter', 'growth', 'enterprise')),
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

SELECT setval('tenants_id_seq', GREATEST((SELECT COALESCE(MAX(id), 1) FROM tenants), 1));

CREATE TABLE IF NOT EXISTS users (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    name VARCHAR(100) NOT NULL,
    lastname VARCHAR(100) NOT NULL,
    email VARCHAR(150) UNIQUE NOT NULL,
    password VARCHAR(255) NOT NULL,
    role VARCHAR(20) NOT NULL CHECK (role IN ('superadmin', 'admin', 'coord', 'driver', 'sender')),
    is_active BOOLEAN NOT NULL DEFAULT true,
    fcm_token TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS drivers (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    phonenumber VARCHAR(30) NOT NULL,
    license VARCHAR(50) NOT NULL UNIQUE,
    iduser INTEGER NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS vehicles (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    plate VARCHAR(20) NOT NULL UNIQUE,
    brand VARCHAR(50) NOT NULL,
    model VARCHAR(50) NOT NULL,
    color VARCHAR(30) NOT NULL,
    vehicletype VARCHAR(50) NOT NULL,
    capacity_kg DECIMAL(10,2) NOT NULL DEFAULT 500.00 CHECK (capacity_kg > 0),
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS senders (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    name VARCHAR(120) NOT NULL,
    document VARCHAR(50) NOT NULL,
    address TEXT NOT NULL,
    phonenumber VARCHAR(30) NOT NULL,
    email VARCHAR(150) NOT NULL UNIQUE,
    api_key VARCHAR(255) UNIQUE,
    api_key_prefix VARCHAR(24),
    is_active BOOLEAN NOT NULL DEFAULT true,
    webhook_url TEXT,
    webhook_secret VARCHAR(255),
    user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    plan_tier VARCHAR(30) NOT NULL DEFAULT 'standard',
    api_key_rotated_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS receivers (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    name VARCHAR(100) NOT NULL,
    lastname VARCHAR(100) NOT NULL,
    phonenumber VARCHAR(30) NOT NULL,
    email VARCHAR(150) NOT NULL UNIQUE,
    whatsapp_opt_in BOOLEAN NOT NULL DEFAULT true,
    sms_opt_in BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS comercialinformations (
    id SERIAL PRIMARY KEY,
    cost_sending DECIMAL(12,2) NOT NULL CHECK (cost_sending > 0),
    is_paid BOOLEAN NOT NULL DEFAULT FALSE,
    payment_reference VARCHAR(120),
    payment_gateway VARCHAR(40),
    paid_at TIMESTAMP,
    currency VARCHAR(10) NOT NULL DEFAULT 'COP'
);

CREATE TABLE IF NOT EXISTS addresspackages (
    id SERIAL PRIMARY KEY,
    origin TEXT NOT NULL,
    destination TEXT NOT NULL,
    delivery_instructions TEXT,
    origin_lat DOUBLE PRECISION,
    origin_lng DOUBLE PRECISION,
    destination_lat DOUBLE PRECISION,
    destination_lng DOUBLE PRECISION
);

CREATE TABLE IF NOT EXISTS orders (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    create_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    assigned_at TIMESTAMP,
    started_at TIMESTAMP,
    completed_at TIMESTAMP,
    estimated_delivery_at TIMESTAMP,
    observation TEXT,
    status VARCHAR(30) NOT NULL DEFAULT 'pendiente'
        CHECK (status IN ('pendiente', 'asignada', 'en camino', 'entregado', 'incidente', 'cancelado')),
    typeservice VARCHAR(50) NOT NULL DEFAULT 'Estándar',
    iddriver INTEGER REFERENCES drivers(id) ON DELETE RESTRICT,
    idvehicle INTEGER REFERENCES vehicles(id) ON DELETE RESTRICT,
    estimated_distance_km DECIMAL(10,2),
    estimated_duration_min INTEGER
);

CREATE TABLE IF NOT EXISTS packages (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    numpackage VARCHAR(60) NOT NULL UNIQUE,
    status VARCHAR(30) NOT NULL DEFAULT 'pendiente'
        CHECK (status IN ('pendiente', 'asignado', 'en camino', 'entregado', 'incidente', 'cancelado')),
    descriptioncontent TEXT,
    weight DECIMAL(8,2) CHECK (weight IS NULL OR weight > 0),
    dimension VARCHAR(100),
    declared_value DECIMAL(12,2) CHECK (declared_value IS NULL OR declared_value >= 0),
    type_package VARCHAR(50),
    is_fragile BOOLEAN NOT NULL DEFAULT FALSE,
    priority VARCHAR(20) NOT NULL DEFAULT 'normal' CHECK (priority IN ('baja', 'normal', 'alta', 'urgente')),
    estimated_delivery_at TIMESTAMP,
    delivered_at TIMESTAMP,
    external_source VARCHAR(40),
    external_order_id VARCHAR(120),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    idaddresspackage INTEGER NOT NULL REFERENCES addresspackages(id),
    idcomercialinformation INTEGER NOT NULL REFERENCES comercialinformations(id),
    idsender INTEGER NOT NULL REFERENCES senders(id),
    idreceivers INTEGER NOT NULL REFERENCES receivers(id),
    idorder INTEGER REFERENCES orders(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS informationdeliveries (
    id SERIAL PRIMARY KEY,
    observations TEXT,
    signature_received TEXT,
    photo_delivery TEXT,
    evidence_hash VARCHAR(64),
    delivered_lat DOUBLE PRECISION,
    delivered_lng DOUBLE PRECISION,
    delivered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    reason_cancellation TEXT,
    idpackage INTEGER NOT NULL UNIQUE REFERENCES packages(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS tracks (
    id SERIAL PRIMARY KEY,
    timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    recorded_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    location GEOGRAPHY(POINT, 4326) NOT NULL,
    accuracy_m DOUBLE PRECISION,
    speed_kmh DOUBLE PRECISION,
    heading DOUBLE PRECISION,
    is_simulated BOOLEAN NOT NULL DEFAULT FALSE,
    idorder INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS deliverystops (
    id SERIAL PRIMARY KEY,
    stoplocation GEOGRAPHY(POINT, 4326) NOT NULL,
    typestop VARCHAR(30) NOT NULL CHECK (typestop IN ('Parada', 'Recogida', 'Entrega', 'Incidente')),
    timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    description TEXT,
    evidence TEXT,
    priority INTEGER NOT NULL DEFAULT 1,
    idorder INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    idpackage INTEGER REFERENCES packages(id) ON DELETE SET NULL
);

-- Gestión nativa unificada de incidentes (Horizonte 1)
CREATE TABLE IF NOT EXISTS incidents (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    idorder INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    idpackage INTEGER REFERENCES packages(id) ON DELETE SET NULL,
    iddriver INTEGER REFERENCES drivers(id) ON DELETE SET NULL,
    idstop INTEGER REFERENCES deliverystops(id) ON DELETE SET NULL,
    category VARCHAR(50) NOT NULL DEFAULT 'other',
    severity VARCHAR(20) NOT NULL DEFAULT 'medium' CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    status VARCHAR(20) NOT NULL DEFAULT 'abierto' CHECK (status IN ('abierto', 'en_progreso', 'cerrado')),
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

-- Auditoría legal (RN-35: retención mínima 12 meses)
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

-- Idempotencia B2B y cola offline móvil (RN-16 / RN-27)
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

-- Patrón Outbox Transaccional para RabbitMQ y notificaciones (RN-33 / RN-34)
CREATE TABLE IF NOT EXISTS outbox_events (
    id BIGSERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    event_type VARCHAR(80) NOT NULL,
    routing_key VARCHAR(120) NOT NULL,
    payload JSONB NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'published', 'failed', 'dead')),
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    last_error TEXT,
    next_retry_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    published_at TIMESTAMP
);

-- Historial omnicanal (Horizonte 3: Email, Push, WhatsApp, SMS)
CREATE TABLE IF NOT EXISTS notification_logs (
    id BIGSERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    channel VARCHAR(20) NOT NULL CHECK (channel IN ('email', 'push', 'whatsapp', 'sms')),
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

-- Facturación consolidada B2B y pagos (Horizontes 3-4)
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
    status VARCHAR(20) NOT NULL DEFAULT 'issued' CHECK (status IN ('draft', 'issued', 'paid', 'overdue', 'void')),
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

-- Integraciones e-commerce nativas (Horizonte 4: Shopify, WooCommerce, VTEX)
CREATE TABLE IF NOT EXISTS ecommerce_integrations (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 1 REFERENCES tenants(id),
    sender_id INTEGER NOT NULL REFERENCES senders(id) ON DELETE CASCADE,
    platform VARCHAR(30) NOT NULL CHECK (platform IN ('shopify', 'woocommerce', 'vtex')),
    store_url TEXT NOT NULL,
    webhook_secret VARCHAR(255) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Índices B-Tree y GIST
CREATE INDEX IF NOT EXISTS idx_users_tenant_email ON users(tenant_id, email);
CREATE INDEX IF NOT EXISTS idx_drivers_tenant_license ON drivers(tenant_id, license);
CREATE INDEX IF NOT EXISTS idx_vehicles_tenant_plate ON vehicles(tenant_id, plate);
CREATE INDEX IF NOT EXISTS idx_senders_tenant_email ON senders(tenant_id, email);
CREATE INDEX IF NOT EXISTS idx_senders_document ON senders(document);
CREATE INDEX IF NOT EXISTS idx_senders_api_key ON senders(api_key) WHERE api_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_receivers_email ON receivers(email);
CREATE INDEX IF NOT EXISTS idx_orders_tenant_status ON orders(tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_orders_driver_status ON orders(iddriver, status);
CREATE INDEX IF NOT EXISTS idx_orders_vehicle_status ON orders(idvehicle, status);
CREATE INDEX IF NOT EXISTS idx_packages_numpackage ON packages(numpackage);
CREATE INDEX IF NOT EXISTS idx_packages_tenant_status ON packages(tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_packages_order ON packages(idorder);
CREATE INDEX IF NOT EXISTS idx_packages_sender ON packages(idsender);
CREATE INDEX IF NOT EXISTS idx_tracks_order_ts ON tracks(idorder, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_tracks_location ON tracks USING GIST(location);
CREATE INDEX IF NOT EXISTS idx_deliverystops_order ON deliverystops(idorder, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_deliverystops_location ON deliverystops USING GIST(stoplocation);
CREATE INDEX IF NOT EXISTS idx_incidents_tenant_status ON incidents(tenant_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_incidents_order ON incidents(idorder);
CREATE INDEX IF NOT EXISTS idx_audit_logs_tenant_created ON audit_logs(tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_entity ON audit_logs(entity_type, entity_id);
CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_events(status, next_retry_at) WHERE status IN ('pending', 'failed');
CREATE INDEX IF NOT EXISTS idx_notification_logs_created ON notification_logs(tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_invoices_sender ON invoices(sender_id, created_at DESC);
