-- ═══════════════════════════════════════════════════════════════════════════
-- PROTRACK — HARDENING MULTI-TENANT SAAS COMPLETO (FASE 0 + FASE 1 + FASE 2)
-- Idempotente: seguro para ejecutarse sobre BD existente o nueva.
-- ═══════════════════════════════════════════════════════════════════════════

-- 1. Ampliar tabla tenants (branding, config regional, cuotas, suspensión, feature flags)
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS logo_url TEXT;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS primary_color VARCHAR(20) NOT NULL DEFAULT '#0B5FFF';
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS secondary_color VARCHAR(20) NOT NULL DEFAULT '#0F172A';
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS custom_domain VARCHAR(150);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS support_email VARCHAR(150);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS support_phone VARCHAR(40);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS coordinator_email VARCHAR(150);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS tax_id VARCHAR(50);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS address TEXT;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS timezone VARCHAR(64) NOT NULL DEFAULT 'America/Bogota';
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS currency VARCHAR(10) NOT NULL DEFAULT 'COP';
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS tax_rate DECIMAL(6,4) NOT NULL DEFAULT 0.1900;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS default_lat DOUBLE PRECISION NOT NULL DEFAULT 10.3910;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS default_lng DOUBLE PRECISION NOT NULL DEFAULT -75.4794;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS package_prefix VARCHAR(16) NOT NULL DEFAULT 'PTK';
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS storage_limit_mb INTEGER NOT NULL DEFAULT 10240;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS trial_ends_at TIMESTAMP;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS suspended_at TIMESTAMP;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS suspended_reason TEXT;
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS features JSONB NOT NULL DEFAULT '{"vrp_routing":true,"omnichannel":true,"ecommerce":true,"b2b_portal":true,"custom_domain":false,"audit_export":true}'::jsonb;

CREATE UNIQUE INDEX IF NOT EXISTS idx_tenants_custom_domain
    ON tenants (LOWER(custom_domain))
    WHERE custom_domain IS NOT NULL AND custom_domain <> '';

-- Completar defaults del tenant raíz (ProTrack Colombia)
UPDATE tenants
SET coordinator_email = COALESCE(NULLIF(coordinator_email, ''), 'coord@protrack.co'),
    support_email     = COALESCE(NULLIF(support_email, ''), 'soporte@protrack.co'),
    features          = '{"vrp_routing":true,"omnichannel":true,"ecommerce":true,"b2b_portal":true,"custom_domain":true,"audit_export":true}'::jsonb
WHERE id = 1;

-- 2. Promover al dueño de la plataforma (usuario raíz id=1 en tenant 1) a superadmin
UPDATE users
SET role = 'superadmin', updated_at = CURRENT_TIMESTAMP
WHERE id = 1 AND tenant_id = 1 AND role = 'admin';

-- 3. Asegurar tenant_id en tablas operativas hijas e idempotencia (para RLS y trazabilidad directa)
ALTER TABLE tracks ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE deliverystops ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE informationdeliveries ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;
ALTER TABLE idempotency_keys ADD COLUMN IF NOT EXISTS tenant_id INTEGER NOT NULL DEFAULT 1;

-- Backfill de tenant_id real desde orders/packages
UPDATE tracks t
SET tenant_id = o.tenant_id
FROM orders o
WHERE t.idorder = o.id AND t.tenant_id <> o.tenant_id;

UPDATE deliverystops ds
SET tenant_id = o.tenant_id
FROM orders o
WHERE ds.idorder = o.id AND ds.tenant_id <> o.tenant_id;

UPDATE informationdeliveries idv
SET tenant_id = p.tenant_id
FROM packages p
WHERE idv.idpackage = p.id AND idv.tenant_id <> p.tenant_id;

-- 4. Foreign keys faltantes en instalaciones migradas desde v0
DO $$
DECLARE
    tbl TEXT;
    cname TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'users', 'drivers', 'vehicles', 'senders', 'receivers',
        'orders', 'packages', 'tracks', 'deliverystops', 'informationdeliveries',
        'incidents', 'audit_logs', 'outbox_events', 'notification_logs',
        'invoices', 'payment_transactions', 'ecommerce_integrations', 'idempotency_keys'
    ] LOOP
        cname := 'fk_' || tbl || '_tenant_id';
        IF NOT EXISTS (
            SELECT 1 FROM pg_constraint
            WHERE conrelid = tbl::regclass
              AND contype = 'f'
              AND confrelid = 'tenants'::regclass
        ) THEN
            EXECUTE format(
                'ALTER TABLE %I ADD CONSTRAINT %I FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE RESTRICT',
                tbl, cname
            );
        END IF;
    END LOOP;
END $$;

-- 5. Reemplazar UNIQUE globales por UNIQUE compuestos (tenant_id, ...)
ALTER TABLE drivers DROP CONSTRAINT IF EXISTS drivers_license_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_drivers_tenant_license ON drivers (tenant_id, license);

ALTER TABLE vehicles DROP CONSTRAINT IF EXISTS vehicles_plate_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_vehicles_tenant_plate ON vehicles (tenant_id, plate);

ALTER TABLE senders DROP CONSTRAINT IF EXISTS senders_email_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_senders_tenant_email ON senders (tenant_id, LOWER(email));

ALTER TABLE receivers DROP CONSTRAINT IF EXISTS receivers_email_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_receivers_tenant_email ON receivers (tenant_id, LOWER(email));

ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_invoice_number_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_invoices_tenant_number ON invoices (tenant_id, invoice_number);

-- idempotency_keys scoped por tenant
ALTER TABLE idempotency_keys DROP CONSTRAINT IF EXISTS idempotency_keys_key_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_idempotency_tenant_key ON idempotency_keys (tenant_id, key);

-- Índices compuestos para consultas y cuotas rápidas por tenant
CREATE INDEX IF NOT EXISTS idx_users_tenant_role ON users (tenant_id, role);
CREATE INDEX IF NOT EXISTS idx_drivers_tenant_active ON drivers (tenant_id, is_active);
CREATE INDEX IF NOT EXISTS idx_vehicles_tenant_active ON vehicles (tenant_id, is_active);
CREATE INDEX IF NOT EXISTS idx_packages_tenant_created ON packages (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_tenant_created ON orders (tenant_id, create_at DESC);
CREATE INDEX IF NOT EXISTS idx_tracks_tenant_order ON tracks (tenant_id, idorder, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_deliverystops_tenant_order ON deliverystops (tenant_id, idorder);
CREATE INDEX IF NOT EXISTS idx_info_deliveries_tenant_pkg ON informationdeliveries (tenant_id, idpackage);
CREATE INDEX IF NOT EXISTS idx_receivers_tenant_email ON receivers (tenant_id, email);
CREATE INDEX IF NOT EXISTS idx_invoices_tenant_status ON invoices (tenant_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ecom_tenant_sender ON ecommerce_integrations (tenant_id, sender_id);

-- 6. Catálogo de Planes SaaS
CREATE TABLE IF NOT EXISTS saas_plans (
    code VARCHAR(30) PRIMARY KEY,
    name VARCHAR(80) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    monthly_price_cop DECIMAL(14,2) NOT NULL DEFAULT 0,
    annual_price_cop DECIMAL(14,2) NOT NULL DEFAULT 0,
    monthly_package_limit INTEGER NOT NULL,
    max_drivers INTEGER NOT NULL,
    api_rate_limit INTEGER NOT NULL,
    storage_limit_mb INTEGER NOT NULL,
    features JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_public BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO saas_plans (code, name, description, monthly_price_cop, annual_price_cop, monthly_package_limit, max_drivers, api_rate_limit, storage_limit_mb, features)
VALUES
    ('starter', 'Starter', 'Ideal para mensajerías locales y operaciones emergentes.', 199000, 1990000, 5000, 25, 60, 2048,
     '{"vrp_routing":false,"omnichannel":false,"ecommerce":true,"b2b_portal":true,"custom_domain":false,"audit_export":false}'::jsonb),
    ('growth', 'Growth', 'Operadores en expansión con optimización VRP y omnicanalidad.', 499000, 4990000, 25000, 120, 180, 15360,
     '{"vrp_routing":true,"omnichannel":true,"ecommerce":true,"b2b_portal":true,"custom_domain":false,"audit_export":true}'::jsonb),
    ('enterprise', 'Enterprise', 'Operación a gran escala con marca blanca, dominio propio y cuotas amplias.', 1299000, 12990000, 100000, 500, 600, 102400,
     '{"vrp_routing":true,"omnichannel":true,"ecommerce":true,"b2b_portal":true,"custom_domain":true,"audit_export":true}'::jsonb)
ON CONFLICT (code) DO NOTHING;

-- 7. Suscripciones SaaS de cada empresa hacia ProTrack
CREATE TABLE IF NOT EXISTS tenant_subscriptions (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL UNIQUE REFERENCES tenants(id) ON DELETE CASCADE,
    plan_code VARCHAR(30) NOT NULL REFERENCES saas_plans(code),
    status VARCHAR(20) NOT NULL DEFAULT 'active' CHECK (status IN ('trialing', 'active', 'past_due', 'canceled', 'suspended')),
    billing_cycle VARCHAR(15) NOT NULL DEFAULT 'monthly' CHECK (billing_cycle IN ('monthly', 'annual')),
    price_cop DECIMAL(14,2) NOT NULL DEFAULT 0,
    current_period_start TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    current_period_end TIMESTAMP NOT NULL DEFAULT (CURRENT_TIMESTAMP + INTERVAL '30 days'),
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT false,
    gateway VARCHAR(30),
    external_ref VARCHAR(150),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO tenant_subscriptions (tenant_id, plan_code, status, billing_cycle, price_cop, current_period_end)
SELECT id, plan, 'active', 'monthly', 0, CURRENT_TIMESTAMP + INTERVAL '365 days'
FROM tenants
ON CONFLICT (tenant_id) DO NOTHING;

-- 8. Facturación SaaS (ProTrack -> Tenant; separada de `invoices` que es Tenant -> Sender B2B)
CREATE TABLE IF NOT EXISTS saas_invoices (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    invoice_number VARCHAR(60) NOT NULL UNIQUE,
    plan_code VARCHAR(30) NOT NULL REFERENCES saas_plans(code),
    billing_cycle VARCHAR(15) NOT NULL DEFAULT 'monthly',
    period_start TIMESTAMP NOT NULL,
    period_end TIMESTAMP NOT NULL,
    subtotal DECIMAL(14,2) NOT NULL DEFAULT 0,
    tax DECIMAL(14,2) NOT NULL DEFAULT 0,
    total_amount DECIMAL(14,2) NOT NULL DEFAULT 0,
    currency VARCHAR(10) NOT NULL DEFAULT 'COP',
    status VARCHAR(20) NOT NULL DEFAULT 'issued' CHECK (status IN ('draft', 'issued', 'paid', 'overdue', 'void')),
    checkout_url TEXT,
    gateway VARCHAR(40),
    external_ref VARCHAR(150),
    paid_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_saas_invoices_tenant ON saas_invoices (tenant_id, created_at DESC);

-- 9. Credenciales e integraciones externas por tenant (secretos cifrados AES-256-GCM)
CREATE TABLE IF NOT EXISTS tenant_integrations (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    provider VARCHAR(40) NOT NULL CHECK (provider IN ('smtp', 'whatsapp', 'twilio', 'fcm', 'wompi', 'stripe', 'google_maps')),
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    secrets_encrypted TEXT,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (tenant_id, provider)
);

-- 10. Invitaciones de equipo por tenant
CREATE TABLE IF NOT EXISTS tenant_invitations (
    id SERIAL PRIMARY KEY,
    tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    email VARCHAR(150) NOT NULL,
    role VARCHAR(20) NOT NULL CHECK (role IN ('admin', 'coord', 'driver', 'sender')),
    token_hash VARCHAR(64) NOT NULL UNIQUE,
    invited_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
    expires_at TIMESTAMP NOT NULL,
    accepted_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_tenant_invitations_tenant ON tenant_invitations (tenant_id, created_at DESC);

-- 11. Tokens de recuperación de contraseña
CREATE TABLE IF NOT EXISTS password_resets (
    id BIGSERIAL PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    token_hash VARCHAR(64) NOT NULL UNIQUE,
    expires_at TIMESTAMP NOT NULL,
    used_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 12. Sesiones / Refresh Tokens revocables (logout real, suspensión inmediata)
CREATE TABLE IF NOT EXISTS refresh_tokens (
    id BIGSERIAL PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    token_hash VARCHAR(64) NOT NULL UNIQUE,
    expires_at TIMESTAMP NOT NULL,
    revoked_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user ON refresh_tokens (user_id, revoked_at);

-- 13. Uso de almacenamiento por tenant (enforcement cuota storage_limit_mb)
CREATE TABLE IF NOT EXISTS tenant_storage_usage (
    tenant_id INTEGER PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    used_bytes BIGINT NOT NULL DEFAULT 0,
    file_count BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT INTO tenant_storage_usage (tenant_id, used_bytes, file_count)
SELECT id, 0, 0 FROM tenants
ON CONFLICT (tenant_id) DO NOTHING;

-- 14. PostgreSQL Row-Level Security (RLS) como segunda línea de defensa.
-- Nota: El superuser de Postgres omite RLS en migraciones/workers; para enforcement
-- estricto en runtime de producción, conecta la app con un rol sin BYPASSRLS
-- (ej. CREATE ROLE protrack_app LOGIN PASSWORD '...' NOSUPERUSER NOBYPASSRLS;).
-- El helper Go tenanttx.ApplyScope fija app.current_tenant_id y app.is_superadmin.
DO $$
DECLARE
    tbl TEXT;
    pol TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'users', 'drivers', 'vehicles', 'senders', 'receivers',
        'orders', 'packages', 'tracks', 'deliverystops', 'informationdeliveries',
        'incidents', 'audit_logs', 'outbox_events', 'notification_logs',
        'invoices', 'payment_transactions', 'ecommerce_integrations', 'idempotency_keys',
        'tenant_integrations', 'tenant_invitations', 'tenant_subscriptions', 'saas_invoices',
        'refresh_tokens', 'password_resets', 'tenant_storage_usage'
    ] LOOP
        pol := 'rls_tenant_isolation_' || tbl;
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('DROP POLICY IF EXISTS %I ON %I', pol, tbl);
        EXECUTE format(
            $p$
            CREATE POLICY %I ON %I
            USING (
                current_setting('app.bypass_rls', true) = 'true'
                OR current_setting('app.is_superadmin', true) = 'true'
                OR tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::integer
            )
            WITH CHECK (
                current_setting('app.bypass_rls', true) = 'true'
                OR current_setting('app.is_superadmin', true) = 'true'
                OR tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::integer
            )
            $p$,
            pol, tbl
        );
    END LOOP;
END $$;
