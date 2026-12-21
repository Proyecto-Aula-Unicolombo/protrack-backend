-- ═══════════════════════════════════════════════════════════════════════════
-- PROTRACK — DATOS SEMILLA CONSISTENTES (Cartagena de Indias, Colombia)
-- Contraseña de todos los usuarios semilla: Password123!
-- Hash bcrypt (cost 10) generado para Password123!
-- API Keys semilla en texto plano (almacenadas en BD como SHA-256 hex):
--   ABC Logística:          sk_protrack_demo_abc_001
--   Comercial del Caribe:   sk_protrack_demo_caribe_002
--   Distribuidora Cartagena:sk_protrack_demo_ctg_003
-- ═══════════════════════════════════════════════════════════════════════════

INSERT INTO tenants (id, name, slug, plan)
VALUES (1, 'ProTrack Colombia', 'protrack-colombia', 'enterprise')
ON CONFLICT (id) DO NOTHING;

-- Usuarios (password: Password123!)
-- admin@protrack.co es superadmin (dueño de la plataforma SaaS, ve y administra todas las empresas).
INSERT INTO users (id, tenant_id, name, lastname, email, password, role, is_active) VALUES
(1, 1, 'Deiver', 'Vásquez', 'admin@protrack.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'superadmin', true),
(2, 1, 'Juan José', 'Barraza', 'coord@protrack.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'coord', true),
(3, 1, 'Carlos', 'Martínez', 'carlos.martinez@protrack.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'driver', true),
(4, 1, 'Andrés', 'Gómez', 'andres.gomez@protrack.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'driver', true),
(5, 1, 'Laura', 'Paternina', 'laura.paternina@protrack.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'driver', true),
(6, 1, 'Portal', 'ABC Logística', 'b2b@abclogistica.co', '$2b$10$BmE3A0U3TIkqTtYqooqFAeRDS4UNvzg18HlzXO0NcRnF00dzuKFZm', 'sender', true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO drivers (id, tenant_id, phonenumber, license, iduser, is_active) VALUES
(1, 1, '+57 300 456 7890', 'LIC-CTG-001', 3, true),
(2, 1, '+57 301 567 8901', 'LIC-CTG-002', 4, true),
(3, 1, '+57 302 678 9012', 'LIC-CTG-003', 5, true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO vehicles (id, tenant_id, plate, brand, model, color, vehicletype, capacity_kg, is_active) VALUES
(1, 1, 'KTR-101', 'Chevrolet', 'NHR Reward', 'Blanco', 'Furgón', 2500.00, true),
(2, 1, 'KTR-202', 'Renault', 'Kangoo Express', 'Gris', 'Furgoneta', 800.00, true),
(3, 1, 'MTO-303', 'Yamaha', 'NMAX 155', 'Azul', 'Moto', 45.00, true)
ON CONFLICT (id) DO NOTHING;

-- Senders con SHA-256 reales de las API Keys demo
INSERT INTO senders (id, tenant_id, name, document, address, phonenumber, email, api_key, api_key_prefix, is_active, user_id, plan_tier) VALUES
(1, 1, 'ABC Logística S.A.S.', '900123456-1', 'Zona Industrial Mamonal Km 4, Cartagena', '+57 605 668 1000', 'despachos@abclogistica.co',
 encode(sha256('sk_protrack_demo_abc_001'::bytea), 'hex'), 'sk_protrack_demo', true, 6, 'enterprise'),
(2, 1, 'Comercial del Caribe Ltda.', '900234567-2', 'Av. Pedro de Heredia #31-45, Cartagena', '+57 605 669 2000', 'logistica@comercialcaribe.co',
 encode(sha256('sk_protrack_demo_caribe_002'::bytea), 'hex'), 'sk_protrack_demo', true, NULL, 'growth'),
(3, 1, 'Distribuidora Cartagena Express', '900345678-3', 'Calle 30 #18-90 Pie de la Popa, Cartagena', '+57 605 670 3000', 'envios@distcartagena.co',
 encode(sha256('sk_protrack_demo_ctg_003'::bytea), 'hex'), 'sk_protrack_demo', true, NULL, 'standard')
ON CONFLICT (id) DO NOTHING;

INSERT INTO receivers (id, tenant_id, name, lastname, phonenumber, email) VALUES
(1, 1, 'María', 'Rodríguez', '+57 310 111 2233', 'maria.rodriguez@ejemplo.co'),
(2, 1, 'Sebastián', 'Julio', '+57 311 222 3344', 'sebastian.julio@ejemplo.co'),
(3, 1, 'Camila', 'Torres', '+57 312 333 4455', 'camila.torres@ejemplo.co'),
(4, 1, 'Esteban', 'Mendoza', '+57 313 444 5566', 'esteban.mendoza@ejemplo.co')
ON CONFLICT (id) DO NOTHING;

INSERT INTO comercialinformations (id, cost_sending, is_paid, currency) VALUES
(1, 35000.00, true, 'COP'),
(2, 48000.00, false, 'COP'),
(3, 25000.00, true, 'COP'),
(4, 52000.00, false, 'COP')
ON CONFLICT (id) DO NOTHING;

INSERT INTO addresspackages (id, origin, destination, delivery_instructions, origin_lat, origin_lng, destination_lat, destination_lng) VALUES
(1, 'Zona Industrial Mamonal Km 4, Cartagena', 'Bocagrande Cra 2 #8-45 Apto 902, Cartagena', 'Dejar en portería si no responde', 10.3525, -75.5021, 10.4027, -75.5542),
(2, 'Av. Pedro de Heredia #31-45, Cartagena', 'Manga Calle Real #24-18, Cartagena', 'Llamar 10 minutos antes de llegar', 10.4150, -75.5240, 10.4106, -75.5370),
(3, 'Calle 30 #18-90 Pie de la Popa, Cartagena', 'Castillogrande Cra 12 #5-30, Cartagena', 'Mercancía frágil, entregar al titular', 10.4220, -75.5320, 10.3941, -75.5553),
(4, 'Zona Industrial Mamonal Km 4, Cartagena', 'Centro Histórico Calle Don Sancho #36-20, Cartagena', 'Horario comercial 8am - 6pm', 10.3525, -75.5021, 10.4258, -75.5498)
ON CONFLICT (id) DO NOTHING;

INSERT INTO orders (id, tenant_id, create_at, assigned_at, started_at, estimated_delivery_at, observation, status, typeservice, iddriver, idvehicle, estimated_distance_km, estimated_duration_min) VALUES
(1, 1, NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours', NOW() - INTERVAL '1 hour', NOW() + INTERVAL '45 minutes', 'Ruta zona norte Cartagena', 'en camino', 'Express', 1, 1, 11.40, 32),
(2, 1, NOW() - INTERVAL '1 hour', NOW() - INTERVAL '30 minutes', NULL, NOW() + INTERVAL '4 hours', 'Despacho Manga y Centro', 'asignada', 'Estándar', 2, 2, 7.80, 24),
(3, 1, NOW() - INTERVAL '1 day', NOW() - INTERVAL '23 hours', NOW() - INTERVAL '22 hours', NOW() - INTERVAL '20 hours', 'Entrega prioritaria completada', 'entregado', 'Premium', 3, 3, 6.20, 18)
ON CONFLICT (id) DO NOTHING;

UPDATE orders SET completed_at = NOW() - INTERVAL '20 hours' WHERE id = 3;

INSERT INTO packages (id, tenant_id, numpackage, status, descriptioncontent, weight, dimension, declared_value, type_package, is_fragile, priority, estimated_delivery_at, delivered_at, idaddresspackage, idcomercialinformation, idsender, idreceivers, idorder) VALUES
(1, 1, 'PTK-2026-0001', 'en camino', 'Equipos electrónicos de oficina', 4.50, '40x30x20 cm', 1800000.00, 'Electrónicos', true, 'alta', NOW() + INTERVAL '45 minutes', NULL, 1, 1, 1, 1, 1),
(2, 1, 'PTK-2026-0002', 'asignado', 'Textiles y dotación comercial', 8.20, '50x40x30 cm', 650000.00, 'Textiles', false, 'normal', NOW() + INTERVAL '4 hours', NULL, 2, 2, 2, 2, 2),
(3, 1, 'PTK-2026-0003', 'entregado', 'Documentos notariales urgentes', 0.80, '35x25x5 cm', 120000.00, 'Documentos', false, 'urgente', NOW() - INTERVAL '20 hours', NOW() - INTERVAL '20 hours 15 minutes', 3, 3, 3, 3, 3),
(4, 1, 'PTK-2026-0004', 'pendiente', 'Cristalería artesanal', 6.00, '45x35x25 cm', 950000.00, 'Electrodomésticos', true, 'alta', NOW() + INTERVAL '2 days', NULL, 4, 4, 1, 4, NULL)
ON CONFLICT (id) DO NOTHING;

INSERT INTO informationdeliveries (id, observations, signature_received, photo_delivery, evidence_hash, delivered_lat, delivered_lng, delivered_at, idpackage) VALUES
(1, 'Entregado personalmente en recepción con cédula verificada', NULL, '/uploads/demo-pod.svg', 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855', 10.3941, -75.5553, NOW() - INTERVAL '20 hours 15 minutes', 3)
ON CONFLICT (id) DO NOTHING;

INSERT INTO tracks (timestamp, recorded_at, location, accuracy_m, speed_kmh, idorder) VALUES
(NOW() - INTERVAL '45 minutes', NOW() - INTERVAL '45 minutes', ST_SetSRID(ST_MakePoint(-75.5021, 10.3525), 4326)::geography, 12.0, 28.5, 1),
(NOW() - INTERVAL '25 minutes', NOW() - INTERVAL '25 minutes', ST_SetSRID(ST_MakePoint(-75.5240, 10.3820), 4326)::geography, 10.5, 34.0, 1),
(NOW() - INTERVAL '5 minutes',  NOW() - INTERVAL '5 minutes',  ST_SetSRID(ST_MakePoint(-75.5410, 10.3980), 4326)::geography, 8.2,  24.0, 1);

INSERT INTO deliverystops (id, stoplocation, typestop, timestamp, description, priority, idorder, idpackage) VALUES
(1, ST_SetSRID(ST_MakePoint(-75.5240, 10.3820), 4326)::geography, 'Incidente', NOW() - INTERVAL '20 minutes', 'Congestión vehicular en Av. Santander por obra vial', 10, 1, 1)
ON CONFLICT (id) DO NOTHING;

INSERT INTO incidents (id, tenant_id, idorder, idpackage, iddriver, idstop, category, severity, status, description, latitude, longitude) VALUES
(1, 1, 1, 1, 1, 1, 'traffic', 'medium', 'abierto', 'Congestión vehicular en Av. Santander por obra vial', 10.3820, -75.5240)
ON CONFLICT (id) DO NOTHING;

-- Sincronizar secuencias
SELECT setval('users_id_seq', (SELECT COALESCE(MAX(id), 1) FROM users));
SELECT setval('drivers_id_seq', (SELECT COALESCE(MAX(id), 1) FROM drivers));
SELECT setval('vehicles_id_seq', (SELECT COALESCE(MAX(id), 1) FROM vehicles));
SELECT setval('senders_id_seq', (SELECT COALESCE(MAX(id), 1) FROM senders));
SELECT setval('receivers_id_seq', (SELECT COALESCE(MAX(id), 1) FROM receivers));
SELECT setval('comercialinformations_id_seq', (SELECT COALESCE(MAX(id), 1) FROM comercialinformations));
SELECT setval('addresspackages_id_seq', (SELECT COALESCE(MAX(id), 1) FROM addresspackages));
SELECT setval('orders_id_seq', (SELECT COALESCE(MAX(id), 1) FROM orders));
SELECT setval('packages_id_seq', (SELECT COALESCE(MAX(id), 1) FROM packages));
SELECT setval('informationdeliveries_id_seq', (SELECT COALESCE(MAX(id), 1) FROM informationdeliveries));
SELECT setval('deliverystops_id_seq', (SELECT COALESCE(MAX(id), 1) FROM deliverystops));
SELECT setval('incidents_id_seq', (SELECT COALESCE(MAX(id), 1) FROM incidents));
