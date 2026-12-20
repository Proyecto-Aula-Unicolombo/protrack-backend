# 📦 Shipping App Backend

API REST para sistema de gestión de entregas y logística construido con **Go**, **Fiber v3**, **PostgreSQL** y **PostGIS**.

---

## 📋 Tabla de Contenidos

- [Arquitectura](#-arquitectura)
- [Tecnologías](#-tecnologías)
- [Estructura del Proyecto](#-estructura-del-proyecto)
- [Requisitos Previos](#-requisitos-previos)
- [Instalación](#-instalación)
- [Configuración](#-configuración)
- [Ejecución](#-ejecución)
- [API Endpoints](#-api-endpoints)
- [Entidades del Dominio](#-entidades-del-dominio)
- [Autenticación y Autorización](#-autenticación-y-autorización)
- [Sistema de Tracking en Tiempo Real](#-sistema-de-tracking-en-tiempo-real)
- [Testing](#-testing)
- [Despliegue](#-despliegue)

---

## 🏗️ Arquitectura

El proyecto implementa **Arquitectura Hexagonal (Ports & Adapters)** combinada con **Clean Architecture**, lo que garantiza:

- ✅ **Separación de responsabilidades**
- ✅ **Independencia de frameworks**
- ✅ **Testabilidad**
- ✅ **Mantenibilidad**
- ✅ **Escalabilidad**

### Capas de la Arquitectura

```
protrack-backend/
│
├── internal/app/
│   ├── domain/              # Capa de Dominio (Entidades, Puertos, Servicios)
│   │   ├── entities/        # Modelos de negocio
│   │   ├── ports/           # Interfaces (Repositorios, Servicios)
│   │   └── services/        # Lógica de dominio
│   │
│   ├── application/         # Capa de Aplicación (Casos de Uso)
│   │   ├── auth/           # Autenticación
│   │   ├── orders/         # Gestión de órdenes
│   │   ├── users/          # Gestión de usuarios
│   │   ├── vehicles/       # Gestión de vehículos
│   │   ├── delivery/       # Entregas
│   │   ├── tracks/         # Rastreo GPS
│   │   └── tracking/       # Seguimiento público
│   │
│   └── infrastructure/      # Capa de Infraestructura (Adaptadores)
│       ├── adapters/       # Implementaciones de repositorios
│       ├── database/       # Configuración de BD y SQL
│       └── fiber/          # Handlers y Routers (HTTP)
│
├── externalServices/        # Servicios externos
│   ├── auth/               # JWT Service
│   └── services/           # API Key Service
│
├── middleware/              # Middlewares (Auth, CORS, etc.)
└── utils/                   # Utilidades compartidas
```

---

## 🛠️ Tecnologías

### Backend
- **Go 1.25+** - Lenguaje de programación
- **Fiber v3** - Framework web de alto rendimiento
- **PostgreSQL 16** - Base de datos relacional
- **PostGIS** - Extensión geoespacial para PostgreSQL
- **golang-jwt/jwt** - Manejo de JSON Web Tokens
- **bcrypt** - Hash de contraseñas
- **WebSocket** - Comunicación en tiempo real

### DevOps
- **Docker** - Contenedorización
- **Docker Compose** - Orquestación de contenedores
- **Alpine Linux** - Imagen base ligera

---

## 📁 Estructura del Proyecto

```
protrack-backend/
├── main.go                          # Punto de entrada de la aplicación
├── go.mod                           # Dependencias de Go
├── go.sum                           # Checksums de dependencias
├── Dockerfile                       # Imagen Docker de la aplicación
├── docker-compose.yaml              # Orquestación de servicios
├── .gitignore                       # Archivos ignorados por Git
├── .env                             # Variables de entorno (NO en repo)
├── README.md                        # Esta documentación
├── TRACKING_SYSTEM.md               # Documentación del sistema de tracking
│
└── internal/
    ├── app/
    │   ├── application/             # Casos de uso por módulo
    │   │   ├── auth/
    │   │   ├── delivery/
    │   │   ├── orders/
    │   │   ├── tracking/
    │   │   ├── tracks/
    │   │   ├── UsePackages/
    │   │   ├── users/
    │   │   └── vehicles/
    │   │
    │   ├── domain/
    │   │   ├── entities/            # Entidades de negocio
    │   │   │   ├── addressPackage.go
    │   │   │   ├── comercialInformation.go
    │   │   │   ├── deliveryStop.go
    │   │   │   ├── driver.go
    │   │   │   ├── informationDelivery.go
    │   │   │   ├── order.go
    │   │   │   ├── package.go
    │   │   │   ├── receiver.go
    │   │   │   ├── sender.go
    │   │   │   ├── statusDelivery.go
    │   │   │   ├── track.go
    │   │   │   ├── user.go
    │   │   │   └── vehicle.go
    │   │   │
    │   │   ├── ports/               # Interfaces
    │   │   └── services/            # Lógica de dominio
    │   │
    │   └── infrastructure/
    │       ├── adapters/            # Implementación de repositorios
    │       │   └── ws/              # WebSocket Hub
    │       │
    │       ├── database/
    │       │   ├── config/          # Configuración de conexión
    │       │   └── sql/             # Scripts SQL
    │       │       └── init/        # Scripts de inicialización
    │       │
    │       └── fiber/
    │           ├── handlers/        # Controladores HTTP
    │           └── routers/         # Definición de rutas
    │
    ├── externalServices/
    │   ├── auth/
    │   │   └── jwt_service.go       # Servicio de JWT
    │   └── services/
    │       └── apiKey_service.go    # Servicio de API Keys
    │
    ├── middleware/
    │   └── dualAuth.go              # Middleware de autenticación
    │
    └── utils/
        ├── initFiber.go             # Inicialización de Fiber
        ├── pagination.go            # Utilidad de paginación
        └── passwordHash.go          # Utilidad de hash de contraseñas
```

---

## 📋 Requisitos Previos

- **Go 1.25+** - [Descargar](https://golang.org/dl/)
- **Docker & Docker Compose** - [Descargar](https://www.docker.com/get-started)
- **PostgreSQL 16** con extensión **PostGIS** (opcional si usas Docker)
- **Git** - [Descargar](https://git-scm.com/downloads)

---

## 💿 Instalación

### 1. Clonar el Repositorio

```bash
git clone <repository-url>
cd protrack-backend
```

### 2. Instalar Dependencias

```bash
go mod download
```

---

## ⚙️ Configuración

### Variables de Entorno

Crear archivo `.env` en la raíz del proyecto:

```env
# Database Configuration
DB_HOST=localhost
DB_PORT=5433
DB_USER=postgres
DB_PASSWORD=your_password
DB_NAME=shipping_db

# JWT Secret
JWT_SECRET=your-super-secret-jwt-key-change-in-production

# Server Configuration
PORT=8080
```

> ⚠️ **IMPORTANTE**: Nunca subas el archivo `.env` al repositorio. Usa `.env.example` como plantilla.

### Base de Datos

El proyecto usa **PostgreSQL con PostGIS** para soportar operaciones geoespaciales.

#### Opción 1: Con Docker (Recomendado)

```bash
docker-compose up -d db
```

#### Opción 2: PostgreSQL Local

Si tienes PostgreSQL instalado localmente, ejecuta:

```sql
CREATE DATABASE shipping_db;
\c shipping_db;
CREATE EXTENSION postgis;
```

Luego ejecuta los scripts de inicialización ubicados en:
```
internal/app/infrastructure/database/sql/init/
```

---

## 🚀 Ejecución

### Desarrollo Local

```bash
go run main.go
```

El servidor estará disponible en `http://localhost:8080`

### Con Docker Compose

```bash
docker-compose up --build
```

Servicios disponibles:
- **API**: `http://localhost:8000`
- **PostgreSQL**: `localhost:5433`
- **WebSocket**: `ws://localhost:8000/api/v1/ws`

### Verificar que el Servidor Funciona

```bash
curl http://localhost:8080/api/v1/health
```

---

## 🌐 API Endpoints

### Base URL

```
http://localhost:8080/api/v1
```

---

### 🔓 Autenticación

#### Login
```http
POST /api/v1/auth/login
Content-Type: application/json

{
  "email": "user@example.com",
  "password": "password123"
}
```

**Respuesta exitosa:**
```json
{
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
  "user": {
    "id": 1,
    "name": "Juan",
    "lastName": "Pérez",
    "email": "user@example.com",
    "role": "Conductor"
  }
}
```

---

### 👥 Usuarios

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/users` | Crear usuario | ❌ |
| GET | `/users` | Listar usuarios (paginado) | ✅ |
| GET | `/users/:id` | Obtener usuario por ID | ✅ |
| PUT | `/users/:id` | Actualizar usuario | ✅ |
| DELETE | `/users/:id` | Eliminar usuario | ✅ |

**Ejemplo: Crear Usuario**
```http
POST /api/v1/users
Content-Type: application/json

{
  "name": "Carlos",
  "lastName": "Ramírez",
  "email": "carlos@example.com",
  "password": "SecurePass123",
  "role": "Conductor",
  "phoneNumber": "+57 300 123 4567",
  "licenseNo": "ABC123456"
}
```

---

### 🚚 Conductores

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| GET | `/drivers` | Listar conductores | ✅ |
| GET | `/drivers/:id` | Obtener conductor por ID | ✅ |
| PUT | `/drivers/:id` | Actualizar conductor | ✅ |
| DELETE | `/drivers/:id` | Eliminar conductor | ✅ |

---

### 🚗 Vehículos

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/vehicles` | Crear vehículo | ✅ |
| GET | `/vehicles` | Listar vehículos | ✅ |
| GET | `/vehicles/:id` | Obtener vehículo por ID | ✅ |
| PUT | `/vehicles/:id` | Actualizar vehículo | ✅ |
| DELETE | `/vehicles/:id` | Eliminar vehículo | ✅ |

**Ejemplo: Crear Vehículo**
```http
POST /api/v1/vehicles
Authorization: Bearer <token>
Content-Type: application/json

{
  "plate": "ABC123",
  "brand": "Toyota",
  "model": "Hiace",
  "year": 2022,
  "capacity": 1500
}
```

---

### 📦 Paquetes

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/packages` | Crear paquete | ✅ |
| GET | `/packages` | Listar paquetes | ✅ |
| GET | `/packages/:id` | Obtener paquete por ID | ✅ |
| PUT | `/packages/:id` | Actualizar paquete | ✅ |
| DELETE | `/packages/:id` | Eliminar paquete | ✅ |

**Ejemplo: Crear Paquete**
```http
POST /api/v1/packages
Authorization: Bearer <token>
Content-Type: application/json

{
  "descriptionContent": "Documentos importantes",
  "weight": 2.5,
  "dimension": "30x20x10",
  "declaredValue": 50000,
  "typePackage": "Documentos",
  "isFragile": false,
  "addressPackage": {
    "address": "Calle 123 #45-67",
    "city": "Medellín",
    "department": "Antioquia",
    "country": "Colombia",
    "postalCode": "050001"
  },
  "comercialInformation": {
    "businessName": "ABC Logística SAS",
    "nit": "900123456-1"
  },
  "sender": {
    "name": "Juan Pérez",
    "phoneNumber": "+57 300 123 4567",
    "email": "juan@example.com"
  },
  "receiver": {
    "name": "María González",
    "phoneNumber": "+57 300 987 6543"
  }
}
```

---

### 📋 Órdenes

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/orders` | Crear orden | ✅ |
| GET | `/orders` | Listar órdenes | ✅ |
| GET | `/orders/unassigned` | Listar órdenes sin asignar | ✅ |
| GET | `/orders/:id` | Obtener orden por ID | ✅ |
| GET | `/orders/driver/:driverId` | Órdenes por conductor | ✅ |
| PUT | `/orders/:id/assign` | Asignar conductor y vehículo | ✅ |
| PUT | `/orders/:id/status` | Actualizar estado | ✅ |
| DELETE | `/orders/:id` | Eliminar orden | ✅ |

**Ejemplo: Crear Orden**
```http
POST /api/v1/orders
Authorization: Bearer <token>
Content-Type: application/json

{
  "typeService": "Express",
  "observation": "Entrega urgente",
  "packageIDs": [1, 2, 3]
}
```

**Ejemplo: Asignar Orden**
```http
PUT /api/v1/orders/1/assign
Authorization: Bearer <token>
Content-Type: application/json

{
  "driverId": 1,
  "vehicleId": 1
}
```

**Estados de Orden:**
- `Pendiente` - Orden creada, sin asignar
- `En camino` - Conductor en ruta
- `Entregado` - Orden completada
- `Cancelado` - Orden cancelada

---

### 📍 Rastreo GPS (Tracks)

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/tracks` | Registrar ubicación | ✅ |
| GET | `/tracks/order/:orderId` | Historial de ubicaciones | ✅ |
| GET | `/tracks/active-drivers` | Conductores activos | ✅ |

**Ejemplo: Registrar Ubicación (Conductor)**
```http
POST /api/v1/tracks
Authorization: Bearer <token>
Content-Type: application/json

{
  "order_id": 123,
  "latitude": 6.2442,
  "longitude": -75.5812
}
```

**Respuesta:**
```json
{
  "message": "Track created successfully"
}
```

**Comportamiento:**
- Guarda ubicación en BD con PostGIS
- Envía actualización en tiempo real vía WebSocket
- Notifica a admin y cliente de esa orden

---

### 🔍 Seguimiento Público

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| GET | `/tracking/:orderNumber` | Rastreo público de orden | ❌ |

**Ejemplo:**
```http
GET /api/v1/tracking/ORD-123456
```

**Respuesta:**
```json
{
  "order_id": 123,
  "order_number": "ORD-123456",
  "status": "En camino",
  "driver": {
    "name": "Carlos Ramírez",
    "phone": "+57 300 123 4567"
  },
  "current_location": {
    "latitude": 6.2442,
    "longitude": -75.5812,
    "timestamp": "2024-01-20T15:30:00Z"
  },
  "estimated_arrival": "2024-01-20T16:00:00Z"
}
```

---

### 🚛 Entregas (Delivery Stops)

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/deliveries` | Registrar entrega/incidente | ✅ |
| GET | `/deliveries/order/:orderId` | Entregas de una orden | ✅ |
| GET | `/deliveries/incidents` | Listar incidentes | ✅ |
| PUT | `/deliveries/:id` | Actualizar entrega | ✅ |

**Ejemplo: Registrar Entrega**
```http
POST /api/v1/deliveries
Authorization: Bearer <token>
Content-Type: application/json

{
  "orderId": 123,
  "typeStop": "Entrega",
  "latitude": 6.2442,
  "longitude": -75.5812,
  "observations": "Cliente recibió conforme",
  "recipientName": "María González",
  "recipientDocument": "1234567890"
}
```

**Tipos de Stop:**
- `Entrega` - Entrega exitosa
- `Incidente` - Problema durante la entrega
- `Devolución` - Paquete devuelto

---

### 🔌 WebSocket

```
WS: ws://localhost:8080/api/v1/ws
```

**Conexión y Suscripción:**
```javascript
const ws = new WebSocket('ws://localhost:8080/api/v1/ws');

ws.onopen = () => {
  // Suscribirse a actualizaciones
  ws.send(JSON.stringify({
    type: 'subscribe',
    role: 'client',      // 'admin', 'driver', 'client'
    user_id: 123,
    order_ids: [456, 789]
  }));
};

ws.onmessage = (event) => {
  const message = JSON.parse(event.data);
  console.log('Received:', message);
};
```

**Tipos de Mensajes:**

```json
{
  "type": "track_update",
  "payload": {
    "order_id": 123,
    "track_id": 456,
    "latitude": 6.2442,
    "longitude": -75.5812,
    "timestamp": "2024-01-20T15:30:00Z"
  }
}
```

Ver documentación completa en [TRACKING_SYSTEM.md](TRACKING_SYSTEM.md)

---

### 🔑 API Externa (API Gateway)

| Método | Endpoint | Descripción | Auth |
|--------|----------|-------------|------|
| POST | `/external/packages` | Crear paquete (API Key) | API Key |

**Header requerido:**
```
X-API-Key: your-api-key-here
```

---

## 📊 Entidades del Dominio

### User
```go
type User struct {
    ID       uint
    Name     string
    LastName string
    Email    string
    Password string  // Hash bcrypt
    Role     string  // Admin, Coordinador, Conductor, Remitente
}
```

### Driver
```go
type Driver struct {
    ID          uint
    PhoneNumber string
    LicenseNo   string
    IsActive    bool
    UserID      uint
    User        *User
}
```

### Vehicle
```go
type Vehicle struct {
    ID       uint
    Plate    string
    Brand    string
    Model    string
    Year     int
    Capacity float64
}
```

### Order
```go
type Order struct {
    ID          uint
    CreateAt    time.Time
    AssignedAt  *time.Time
    Observation *string
    Status      string      // Pendiente, En camino, Entregado, Cancelado
    TypeService string      // Express, Estándar, Premium
    DriverID    *uint
    VehicleID   *uint
    Driver      *Driver
    Vehicle     *Vehicle
    PackageIDs  []uint
}
```

### Package
```go
type Package struct {
    ID                     uint
    NumPackage             string
    Status                 string
    DescriptionContent     *string
    Weight                 *float64
    Dimension              *string
    DeclaredValue          *float64
    TypePackage            *string
    IsFragile              bool
    CreatedAt              time.Time
    UpdatedAt              *time.Time
    AddressPackageID       uint
    ComercialInformationID uint
    SenderID               uint
    ReceiverID             uint
    OrderID                *uint
}
```

### Track (GPS)
```go
type Track struct {
    ID        uint
    Timestamp time.Time
    Location  geom.Point  // PostGIS Point(latitude, longitude)
    OrderID   uint
}
```

### DeliveryStop
```go
type DeliveryStop struct {
    ID               uint
    TypeStop         string     // Entrega, Incidente, Devolución
    Date             time.Time
    Latitude         float64
    Longitude        float64
    Observations     *string
    RecipientName    *string
    RecipientDocument *string
    OrderID          uint
}
```

---

## 🔐 Autenticación y Autorización

### Flujo de Autenticación

1. **Login** - Usuario envía credenciales a `/api/v1/auth/login`
2. **Validación** - Backend verifica email y contraseña (bcrypt)
3. **JWT** - Se genera token JWT con claims:
   ```json
   {
     "user_id": 1,
     "role": "Conductor",
     "exp": 1705776000
   }
   ```
4. **Respuesta** - Token es enviado al cliente
5. **Uso** - Cliente incluye token en header `Authorization: Bearer <token>`

### Roles del Sistema

| Rol | Permisos |
|-----|----------|
| **Admin** | Acceso total al sistema |
| **Coordinador** | Gestión de órdenes, conductores, vehículos |
| **Conductor** | Ver y actualizar sus órdenes asignadas |
| **Remitente** | Crear órdenes y paquetes, ver seguimiento |

### Middleware de Autenticación

```go
// JWTAuth valida el token JWT en el header Authorization
func JWTAuth(jwtService *auth.JWTService) fiber.Handler {
    return func(c fiber.Ctx) error {
        token := c.Get("Authorization")
        // Validar token...
    }
}
```

### Dual Auth

Algunos endpoints soportan **JWT o API Key**:
```go
middleware.DualAuth(jwtService, apiKeyService)
```

---

## 📡 Sistema de Tracking en Tiempo Real

El sistema implementa rastreo GPS en tiempo real usando **WebSocket** y **PostGIS**.

### Características

- ✅ Ubicaciones GPS almacenadas con PostGIS
- ✅ Broadcast selectivo por rol (Admin, Cliente)
- ✅ Actualizaciones en tiempo real vía WebSocket
- ✅ Historial completo de rutas
- ✅ Dashboard de conductores activos
- ✅ Tracking público para clientes

### Flujo de Datos

```
[Conductor App] → POST /api/v1/tracks (cada 15-30 seg)
       ↓
[Backend] → Guarda en PostgreSQL/PostGIS
       ↓
[WebSocket Hub] → BroadcastToOrder(orderID)
       ↓
[Admin Dashboard] ← Actualiza mapa en tiempo real
[Cliente Web]     ← Muestra ubicación del conductor
```

### Consultas Geoespaciales

PostGIS permite consultas avanzadas:

```sql
-- Obtener tracks dentro de un radio de 5km
SELECT * FROM tracks 
WHERE ST_DWithin(
    location, 
    ST_SetSRID(ST_MakePoint(-75.5812, 6.2442), 4326)::geography,
    5000  -- 5km en metros
);

-- Calcular distancia entre dos puntos
SELECT ST_Distance(
    ST_MakePoint(-75.5812, 6.2442)::geography,
    ST_MakePoint(-75.5900, 6.2500)::geography
) / 1000 AS distance_km;
```

Ver documentación completa en: **[TRACKING_SYSTEM.md](TRACKING_SYSTEM.md)**

---

## 🧪 Testing

### Ejecutar Tests

```bash
# Todos los tests
go test ./...

# Con cobertura
go test -cover ./...

# Verbose
go test -v ./...

# Test específico
go test ./internal/app/application/orders
```

### Tests Recomendados

- Unit tests para casos de uso
- Integration tests para repositorios
- E2E tests para endpoints HTTP
- Mock de base de datos con interfaces

### Ejemplo de Test

```go
func TestCreateOrder(t *testing.T) {
    // Arrange
    mockRepo := &MockOrderRepository{}
    useCase := NewCreateOrderUseCase(mockRepo, ...)
    
    // Act
    order, err := useCase.Execute(orderDTO)
    
    // Assert
    assert.NoError(t, err)
    assert.NotNil(t, order)
}
```

---

## 🚢 Despliegue

### Con Docker Compose (Recomendado)

```bash
# Build y start
docker-compose up -d --build

# Ver logs
docker-compose logs -f app

# Stop
docker-compose down

# Stop y eliminar volúmenes
docker-compose down -v
```

### Build Manual

```bash
# Build
go build -o protrack-backend .

# Run
./protrack-backend
```

### Variables de Entorno Producción

```env
DB_HOST=production-db-host
DB_PORT=5432
DB_USER=prod_user
DB_PASSWORD=super-secure-password
DB_NAME=shipping_db_prod
JWT_SECRET=super-secure-jwt-secret-key-256-bits
PORT=8080
```

---

## 📚 Documentación Adicional

- **[TRACKING_SYSTEM.md](TRACKING_SYSTEM.md)** - Sistema de rastreo en tiempo real
- **[API_EXAMPLES.md](API_EXAMPLES.md)** - Ejemplos de uso de la API (próximamente)
- **[DATABASE_SCHEMA.md](DATABASE_SCHEMA.md)** - Esquema de base de datos (próximamente)

---

## 🤝 Contribución

1. Fork el proyecto
2. Crea una rama para tu feature (`git checkout -b feature/AmazingFeature`)
3. Commit tus cambios (`git commit -m 'Add some AmazingFeature'`)
4. Push a la rama (`git push origin feature/AmazingFeature`)
5. Abre un Pull Request

---

## 📝 Convenciones de Código

- **Go fmt** - Usar `go fmt` antes de commit
- **Linter** - Ejecutar `golangci-lint run`
- **Nombres** - Usar camelCase para variables, PascalCase para tipos
- **Comentarios** - Documentar funciones públicas
- **Error handling** - Siempre verificar errores

---

## 🐛 Troubleshooting

### Error: "Cannot connect to database"

```bash
# Verificar que PostgreSQL está corriendo
docker-compose ps

# Verificar logs de la BD
docker-compose logs db

# Recrear contenedor de BD
docker-compose down -v
docker-compose up -d db
```

### Error: "Port 8080 already in use"

```bash
# Cambiar puerto en .env
PORT=8081

# O matar el proceso
lsof -ti:8080 | xargs kill -9
```

### Error: "PostGIS extension not found"

```sql
-- Conectar a la BD
psql -U postgres -d shipping_db

-- Crear extensión
CREATE EXTENSION postgis;
```

---

## 📞 Contacto y Soporte

- **Documentación**: Ver archivos `.md` en el repositorio
- **Issues**: Reportar bugs en GitHub Issues
- **Email**: support@example.com (cambiar)

---

## 📄 Licencia

Este proyecto es privado y confidencial.

---

## 🙏 Agradecimientos

- **Fiber Framework** - https://gofiber.io
- **PostGIS** - https://postgis.net
- **Go Community** - https://go.dev

---

**Última actualización:** 2024-11-24

**Versión del Backend:** 1.0.0

**Go Version:** 1.25+
