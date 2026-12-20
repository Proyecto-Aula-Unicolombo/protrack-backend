# 🗄️ Esquema de Base de Datos

Documentación completa del esquema de base de datos PostgreSQL + PostGIS.

---

## 📊 Diagrama de Entidad-Relación

```
┌─────────────┐       ┌─────────────┐       ┌─────────────┐
│   Users     │───┐   │   Drivers   │───┐   │  Vehicles   │
│             │   │   │             │   │   │             │
│ • ID (PK)   │   └──▶│ • ID (PK)   │   │   │ • ID (PK)   │
│ • Name      │       │ • PhoneNo   │   │   │ • Plate     │
│ • LastName  │       │ • LicenseNo │   │   │ • Brand     │
│ • Email     │       │ • IsActive  │   │   │ • Model     │
│ • Password  │       │ • UserID(FK)│   │   │ • Year      │
│ • Role      │       └─────────────┘   │   │ • Capacity  │
└─────────────┘                         │   └─────────────┘
                                        │           │
                                        │           │
                                        ▼           ▼
                              ┌─────────────────────────┐
                              │       Orders            │
                              │                         │
                              │ • ID (PK)              │
                              │ • CreateAt             │
                              │ • AssignedAt           │
                              │ • Observation          │
                              │ • Status               │
                              │ • TypeService          │
                              │ • DriverID (FK)        │
                              │ • VehicleID (FK)       │
                              └───────┬─────────────────┘
                                      │
                                      │ 1:N
                                      ▼
                              ┌─────────────┐
                              │  Packages   │
                              │             │
                              │ • ID (PK)   │
                              │ • NumPackage│
                              │ • Status    │
                              │ • Weight    │
                              │ • IsFragile │
                              │ • OrderID(FK)│
                              └──────┬──────┘
                                     │
                    ┌────────────────┼────────────────┐
                    ▼                ▼                ▼
        ┌────────────────┐  ┌──────────────┐  ┌──────────────┐
        │ AddressPackage │  │    Sender    │  │   Receiver   │
        │                │  │              │  │              │
        │ • ID (PK)      │  │ • ID (PK)    │  │ • ID (PK)    │
        │ • Address      │  │ • Name       │  │ • Name       │
        │ • City         │  │ • PhoneNo    │  │ • PhoneNo    │
        │ • Department   │  │ • Email      │  │ • Email      │
        └────────────────┘  └──────────────┘  └──────────────┘

┌─────────────┐              ┌──────────────────┐
│   Tracks    │              │  DeliveryStops   │
│             │              │                  │
│ • ID (PK)   │              │ • ID (PK)        │
│ • Timestamp │              │ • TypeStop       │
│ • Location  │──PostGIS     │ • Date           │
│ • OrderID(FK)│             │ • Latitude       │
└─────────────┘              │ • Longitude      │
                             │ • Observations   │
                             │ • OrderID (FK)   │
                             └──────────────────┘
```

---

## 📋 Tablas Detalladas

### 1. Users (Usuarios)

Tabla principal de usuarios del sistema.

```sql
CREATE TABLE users (
    id SERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    lastname VARCHAR(100) NOT NULL,
    email VARCHAR(255) UNIQUE NOT NULL,
    password VARCHAR(255) NOT NULL,  -- Hash bcrypt
    role VARCHAR(50) NOT NULL,       -- Admin, Coordinador, Conductor, Remitente
    created_at TIMESTAMP DEFAULT NOW(),
    updated_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_users_email ON users(email);
CREATE INDEX idx_users_role ON users(role);
```

**Roles válidos:**
- `Admin` - Acceso total
- `Coordinador` - Gestión de operaciones
- `Conductor` - Acceso a sus órdenes
- `Remitente` - Crear y seguir órdenes

---

### 2. Drivers (Conductores)

Información adicional de usuarios con rol Conductor.

```sql
CREATE TABLE drivers (
    id SERIAL PRIMARY KEY,
    phone_number VARCHAR(20) NOT NULL,
    license_no VARCHAR(50) NOT NULL UNIQUE,
    is_active BOOLEAN DEFAULT TRUE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_drivers_user_id ON drivers(user_id);
CREATE INDEX idx_drivers_license ON drivers(license_no);
CREATE INDEX idx_drivers_active ON drivers(is_active);
```

---

### 3. Vehicles (Vehículos)

Vehículos disponibles para entregas.

```sql
CREATE TABLE vehicles (
    id SERIAL PRIMARY KEY,
    plate VARCHAR(20) UNIQUE NOT NULL,
    brand VARCHAR(50) NOT NULL,
    model VARCHAR(50) NOT NULL,
    year INTEGER NOT NULL,
    capacity DECIMAL(10,2),  -- Capacidad en kg
    is_active BOOLEAN DEFAULT TRUE,
    created_at TIMESTAMP DEFAULT NOW(),
    updated_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_vehicles_plate ON vehicles(plate);
CREATE INDEX idx_vehicles_active ON vehicles(is_active);
```

---

### 4. Orders (Órdenes)

Órdenes de entrega.

```sql
CREATE TABLE orders (
    id SERIAL PRIMARY KEY,
    create_at TIMESTAMP NOT NULL DEFAULT NOW(),
    assigned_at TIMESTAMP,
    observation TEXT,
    status VARCHAR(50) NOT NULL DEFAULT 'Pendiente',
    type_service VARCHAR(50) NOT NULL,  -- Express, Estándar, Premium
    driver_id INTEGER REFERENCES drivers(id) ON DELETE SET NULL,
    vehicle_id INTEGER REFERENCES vehicles(id) ON DELETE SET NULL
);

CREATE INDEX idx_orders_status ON orders(status);
CREATE INDEX idx_orders_driver ON orders(driver_id);
CREATE INDEX idx_orders_vehicle ON orders(vehicle_id);
CREATE INDEX idx_orders_created ON orders(create_at DESC);
```

**Estados válidos:**
- `Pendiente` - Orden creada, sin asignar
- `En camino` - Conductor en ruta
- `Entregado` - Orden completada
- `Cancelado` - Orden cancelada

**Tipos de servicio:**
- `Express` - Entrega el mismo día
- `Estándar` - Entrega en 2-3 días
- `Premium` - Servicio prioritario

---

### 5. Packages (Paquetes)

Paquetes a entregar (una orden puede tener múltiples paquetes).

```sql
CREATE TABLE packages (
    id SERIAL PRIMARY KEY,
    num_package VARCHAR(50) UNIQUE NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'Pendiente',
    description_content TEXT,
    weight DECIMAL(10,2),  -- En kg
    dimension VARCHAR(50),  -- Ej: "30x20x10 cm"
    declared_value DECIMAL(12,2),
    type_package VARCHAR(50),
    is_fragile BOOLEAN DEFAULT FALSE,
    created_at TIMESTAMP DEFAULT NOW(),
    updated_at TIMESTAMP DEFAULT NOW(),
    address_package_id INTEGER NOT NULL REFERENCES address_packages(id),
    comercial_information_id INTEGER NOT NULL REFERENCES comercial_informations(id),
    sender_id INTEGER NOT NULL REFERENCES senders(id),
    receiver_id INTEGER NOT NULL REFERENCES receivers(id),
    order_id INTEGER REFERENCES orders(id) ON DELETE SET NULL
);

CREATE INDEX idx_packages_num ON packages(num_package);
CREATE INDEX idx_packages_status ON packages(status);
CREATE INDEX idx_packages_order ON packages(order_id);
CREATE INDEX idx_packages_created ON packages(created_at DESC);
```

---

### 6. Address_Packages (Direcciones de Paquetes)

Dirección de origen/destino de cada paquete.

```sql
CREATE TABLE address_packages (
    id SERIAL PRIMARY KEY,
    address VARCHAR(255) NOT NULL,
    city VARCHAR(100) NOT NULL,
    department VARCHAR(100) NOT NULL,
    country VARCHAR(100) NOT NULL DEFAULT 'Colombia',
    postal_code VARCHAR(20)
);

CREATE INDEX idx_address_city ON address_packages(city);
```

---

### 7. Comercial_Informations (Información Comercial)

Información del remitente comercial.

```sql
CREATE TABLE comercial_informations (
    id SERIAL PRIMARY KEY,
    business_name VARCHAR(255) NOT NULL,
    nit VARCHAR(50) NOT NULL
);

CREATE INDEX idx_comercial_nit ON comercial_informations(nit);
```

---

### 8. Senders (Remitentes)

Persona o empresa que envía el paquete.

```sql
CREATE TABLE senders (
    id SERIAL PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    email VARCHAR(255),
    created_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_senders_phone ON senders(phone_number);
CREATE INDEX idx_senders_email ON senders(email);
```

---

### 9. Receivers (Destinatarios)

Persona que recibe el paquete.

```sql
CREATE TABLE receivers (
    id SERIAL PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    email VARCHAR(255),
    created_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_receivers_phone ON receivers(phone_number);
```

---

### 10. Tracks (Rastreo GPS)

Historial de ubicaciones GPS de las órdenes.

```sql
CREATE EXTENSION IF NOT EXISTS postgis;

CREATE TABLE tracks (
    id SERIAL PRIMARY KEY,
    timestamp TIMESTAMP NOT NULL DEFAULT NOW(),
    location GEOMETRY(Point, 4326) NOT NULL,  -- PostGIS Point (lat, lng)
    order_id INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE
);

-- Índices para optimización
CREATE INDEX idx_tracks_order ON tracks(order_id);
CREATE INDEX idx_tracks_timestamp ON tracks(timestamp DESC);
CREATE INDEX idx_tracks_location ON tracks USING GIST(location);
```

**Sistema de Coordenadas:**
- SRID 4326 = WGS84 (GPS estándar)
- Formato: `ST_SetSRID(ST_MakePoint(longitude, latitude), 4326)`

**Consultas útiles:**

```sql
-- Obtener última ubicación de una orden
SELECT 
    id,
    ST_Y(location) AS latitude,
    ST_X(location) AS longitude,
    timestamp
FROM tracks
WHERE order_id = 123
ORDER BY timestamp DESC
LIMIT 1;

-- Calcular distancia entre dos puntos (en metros)
SELECT ST_Distance(
    ST_SetSRID(ST_MakePoint(-75.5812, 6.2442), 4326)::geography,
    ST_SetSRID(ST_MakePoint(-75.5900, 6.2500), 4326)::geography
) AS distance_meters;
```

---

### 11. Delivery_Stops (Paradas de Entrega)

Registro de entregas, incidentes y devoluciones.

```sql
CREATE TABLE delivery_stops (
    id SERIAL PRIMARY KEY,
    type_stop VARCHAR(50) NOT NULL,  -- Entrega, Incidente, Devolución
    date TIMESTAMP NOT NULL DEFAULT NOW(),
    latitude DECIMAL(10,8) NOT NULL,
    longitude DECIMAL(11,8) NOT NULL,
    observations TEXT,
    recipient_name VARCHAR(255),
    recipient_document VARCHAR(50),
    order_id INTEGER NOT NULL REFERENCES orders(id) ON DELETE CASCADE
);

CREATE INDEX idx_delivery_stops_order ON delivery_stops(order_id);
CREATE INDEX idx_delivery_stops_type ON delivery_stops(type_stop);
CREATE INDEX idx_delivery_stops_date ON delivery_stops(date DESC);
```

**Tipos de Stop:**
- `Entrega` - Entrega exitosa
- `Incidente` - Problema durante la entrega (dirección incorrecta, cliente ausente, etc.)
- `Devolución` - Paquete devuelto al remitente

---

### 12. Information_Deliveries (Información de Entregas)

Detalles adicionales de entregas.

```sql
CREATE TABLE information_deliveries (
    id SERIAL PRIMARY KEY,
    description TEXT NOT NULL,
    photo_url VARCHAR(500),
    delivery_stop_id INTEGER NOT NULL REFERENCES delivery_stops(id) ON DELETE CASCADE,
    created_at TIMESTAMP DEFAULT NOW()
);

CREATE INDEX idx_info_delivery_stop ON information_deliveries(delivery_stop_id);
```

---

### 13. Status_Deliveries (Estados de Entregas)

Historial de cambios de estado de paquetes.

```sql
CREATE TABLE status_deliveries (
    id SERIAL PRIMARY KEY,
    status VARCHAR(50) NOT NULL,
    date TIMESTAMP NOT NULL DEFAULT NOW(),
    location VARCHAR(255),
    package_id INTEGER NOT NULL REFERENCES packages(id) ON DELETE CASCADE
);

CREATE INDEX idx_status_package ON status_deliveries(package_id);
CREATE INDEX idx_status_date ON status_deliveries(date DESC);
```

---

## 🔗 Relaciones

### Uno a Uno (1:1)
- `User` ↔ `Driver` (Un usuario puede ser conductor)

### Uno a Muchos (1:N)
- `Order` → `Package` (Una orden tiene múltiples paquetes)
- `Order` → `Track` (Una orden tiene múltiples ubicaciones GPS)
- `Order` → `DeliveryStop` (Una orden tiene múltiples paradas)
- `Package` → `StatusDelivery` (Un paquete tiene historial de estados)

### Muchos a Uno (N:1)
- `Order` → `Driver` (Muchas órdenes para un conductor)
- `Order` → `Vehicle` (Muchas órdenes para un vehículo)
- `Package` → `AddressPackage` (Muchos paquetes a una dirección)
- `Package` → `Sender` (Muchos paquetes de un remitente)
- `Package` → `Receiver` (Muchos paquetes a un destinatario)

---

## 🔒 Restricciones e Integridad

### Constraints

```sql
-- Email único
ALTER TABLE users ADD CONSTRAINT uk_users_email UNIQUE(email);

-- Placa única
ALTER TABLE vehicles ADD CONSTRAINT uk_vehicles_plate UNIQUE(plate);

-- Licencia única
ALTER TABLE drivers ADD CONSTRAINT uk_drivers_license UNIQUE(license_no);

-- Número de paquete único
ALTER TABLE packages ADD CONSTRAINT uk_packages_num UNIQUE(num_package);

-- Estado válido
ALTER TABLE orders ADD CONSTRAINT chk_orders_status 
    CHECK (status IN ('Pendiente', 'En camino', 'Entregado', 'Cancelado'));

-- Tipo de servicio válido
ALTER TABLE orders ADD CONSTRAINT chk_orders_service 
    CHECK (type_service IN ('Express', 'Estándar', 'Premium'));
```

### Foreign Keys con Cascada

```sql
-- Eliminar usuario → Eliminar conductor
ALTER TABLE drivers 
    ADD CONSTRAINT fk_drivers_user 
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

-- Eliminar orden → Eliminar tracks
ALTER TABLE tracks 
    ADD CONSTRAINT fk_tracks_order 
    FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE;

-- Eliminar orden → Eliminar delivery stops
ALTER TABLE delivery_stops 
    ADD CONSTRAINT fk_delivery_order 
    FOREIGN KEY (order_id) REFERENCES orders(id) ON DELETE CASCADE;
```

---

## 📊 Vistas Útiles

### Vista: Órdenes con Detalles

```sql
CREATE OR REPLACE VIEW v_orders_details AS
SELECT 
    o.id,
    o.create_at,
    o.status,
    o.type_service,
    u.name || ' ' || u.lastname AS driver_name,
    v.plate AS vehicle_plate,
    COUNT(p.id) AS total_packages,
    SUM(p.weight) AS total_weight
FROM orders o
LEFT JOIN drivers d ON o.driver_id = d.id
LEFT JOIN users u ON d.user_id = u.id
LEFT JOIN vehicles v ON o.vehicle_id = v.id
LEFT JOIN packages p ON p.order_id = o.id
GROUP BY o.id, u.name, u.lastname, v.plate;
```

### Vista: Conductores Activos con Órdenes

```sql
CREATE OR REPLACE VIEW v_active_drivers AS
SELECT 
    d.id AS driver_id,
    u.name || ' ' || u.lastname AS driver_name,
    d.phone_number,
    COUNT(o.id) AS active_orders,
    MAX(t.timestamp) AS last_location_time,
    ST_Y(MAX(t.location)) AS last_latitude,
    ST_X(MAX(t.location)) AS last_longitude
FROM drivers d
INNER JOIN users u ON d.user_id = u.id
LEFT JOIN orders o ON o.driver_id = d.id AND o.status = 'En camino'
LEFT JOIN tracks t ON t.order_id = o.id
WHERE d.is_active = TRUE
GROUP BY d.id, u.name, u.lastname, d.phone_number;
```

---

## 🎯 Funciones Almacenadas

### Función: Calcular Distancia

```sql
CREATE OR REPLACE FUNCTION calculate_distance(
    lat1 DECIMAL, 
    lng1 DECIMAL, 
    lat2 DECIMAL, 
    lng2 DECIMAL
) RETURNS DECIMAL AS $$
BEGIN
    RETURN ST_Distance(
        ST_SetSRID(ST_MakePoint(lng1, lat1), 4326)::geography,
        ST_SetSRID(ST_MakePoint(lng2, lat2), 4326)::geography
    ) / 1000; -- Retorna en kilómetros
END;
$$ LANGUAGE plpgsql;
```

### Función: Asignar Orden

```sql
CREATE OR REPLACE FUNCTION assign_order(
    p_order_id INTEGER,
    p_driver_id INTEGER,
    p_vehicle_id INTEGER
) RETURNS BOOLEAN AS $$
BEGIN
    UPDATE orders 
    SET 
        driver_id = p_driver_id,
        vehicle_id = p_vehicle_id,
        assigned_at = NOW(),
        status = 'En camino'
    WHERE id = p_order_id;
    
    RETURN FOUND;
END;
$$ LANGUAGE plpgsql;
```

---

## 🔄 Triggers

### Trigger: Actualizar timestamp

```sql
CREATE OR REPLACE FUNCTION update_timestamp()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_users_update
    BEFORE UPDATE ON users
    FOR EACH ROW
    EXECUTE FUNCTION update_timestamp();

CREATE TRIGGER trg_packages_update
    BEFORE UPDATE ON packages
    FOR EACH ROW
    EXECUTE FUNCTION update_timestamp();
```

---

## 📈 Índices de Rendimiento

```sql
-- Índices compuestos
CREATE INDEX idx_orders_driver_status ON orders(driver_id, status);
CREATE INDEX idx_packages_order_status ON packages(order_id, status);
CREATE INDEX idx_tracks_order_timestamp ON tracks(order_id, timestamp DESC);

-- Índices para búsquedas de texto
CREATE INDEX idx_users_name ON users USING gin(to_tsvector('spanish', name || ' ' || lastname));
CREATE INDEX idx_packages_description ON packages USING gin(to_tsvector('spanish', description_content));
```

---

## 🔧 Mantenimiento

### Backup

```bash
# Backup completo
pg_dump -U postgres -d shipping_db > backup_$(date +%Y%m%d).sql

# Backup con PostGIS
pg_dump -U postgres -d shipping_db --format=custom > backup.dump

# Restore
pg_restore -U postgres -d shipping_db backup.dump
```

### Vacuum y Analyze

```sql
-- Optimizar tablas
VACUUM ANALYZE users;
VACUUM ANALYZE orders;
VACUUM ANALYZE tracks;

-- Vacuum completo
VACUUM FULL;
```

---

**Última actualización:** 2024-11-24

**PostgreSQL Version:** 16+

**PostGIS Version:** 3.4+
