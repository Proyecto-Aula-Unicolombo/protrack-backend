# 🔌 Ejemplos de Uso de la API

Guía práctica con ejemplos para interactuar con la API REST del sistema de envíos.

---

## ⚙️ Configuración

```bash
BASE_URL="http://localhost:8080/api/v1"
TOKEN="your-jwt-token-here"
```

---

## 🔐 Autenticación

### Login

```bash
curl -X POST ${BASE_URL}/auth/login \
  -H "Content-Type: application/json" \
  -d '{
    "email": "carlos.ramirez@example.com",
    "password": "SecurePass123"
  }'
```

**Respuesta:**
```json
{
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...",
  "user": {
    "id": 1,
    "name": "Carlos",
    "role": "Conductor"
  }
}
```

---

## 👥 Usuarios

### Crear Usuario Conductor

```bash
curl -X POST ${BASE_URL}/users \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Miguel",
    "lastName": "Torres",
    "email": "miguel.torres@example.com",
    "password": "SecurePass456",
    "role": "Conductor",
    "phoneNumber": "+57 301 234 5678",
    "licenseNo": "XYZ789012"
  }'
```

### Listar Usuarios

```bash
curl -X GET "${BASE_URL}/users?page=1&limit=10" \
  -H "Authorization: Bearer ${TOKEN}"
```

---

## 🚗 Vehículos

### Crear Vehículo

```bash
curl -X POST ${BASE_URL}/vehicles \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "plate": "XYZ789",
    "brand": "Nissan",
    "model": "Urvan",
    "year": 2023,
    "capacity": 1800.5
  }'
```

### Listar Vehículos

```bash
curl -X GET "${BASE_URL}/vehicles?page=1&limit=10" \
  -H "Authorization: Bearer ${TOKEN}"
```

---

## 📦 Paquetes

### Crear Paquete

```bash
curl -X POST ${BASE_URL}/packages \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "descriptionContent": "Documentos legales",
    "weight": 1.5,
    "dimension": "35x25x5 cm",
    "declaredValue": 100000,
    "typePackage": "Documentos",
    "isFragile": false,
    "addressPackage": {
      "address": "Carrera 43A #1-50",
      "city": "Medellín",
      "department": "Antioquia",
      "country": "Colombia"
    },
    "comercialInformation": {
      "businessName": "ABC Logística SAS",
      "nit": "900123456-1"
    },
    "sender": {
      "name": "Juan Pérez",
      "phoneNumber": "+57 300 111 2222",
      "email": "juan.perez@abc.com"
    },
    "receiver": {
      "name": "María González",
      "phoneNumber": "+57 301 333 4444"
    }
  }'
```

---

## 📋 Órdenes

### Crear Orden

```bash
curl -X POST ${BASE_URL}/orders \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "typeService": "Express",
    "observation": "Entrega urgente",
    "packageIDs": [1, 2, 3]
  }'
```

### Asignar Conductor y Vehículo

```bash
curl -X PUT ${BASE_URL}/orders/1/assign \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "driverId": 1,
    "vehicleId": 1
  }'
```

### Actualizar Estado

```bash
curl -X PUT ${BASE_URL}/orders/1/status \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "status": "Entregado"
  }'
```

---

## 📍 Tracking GPS

### Registrar Ubicación

```bash
curl -X POST ${BASE_URL}/tracks \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "order_id": 1,
    "latitude": 6.2442,
    "longitude": -75.5812
  }'
```

### Obtener Historial

```bash
curl -X GET "${BASE_URL}/tracks/order/1?limit=50" \
  -H "Authorization: Bearer ${TOKEN}"
```

### Conductores Activos

```bash
curl -X GET ${BASE_URL}/tracks/active-drivers \
  -H "Authorization: Bearer ${TOKEN}"
```

---

## 🔌 WebSocket

```javascript
const ws = new WebSocket('ws://localhost:8080/api/v1/ws');

ws.onopen = () => {
  ws.send(JSON.stringify({
    type: 'subscribe',
    role: 'client',
    order_ids: [1, 2]
  }));
};

ws.onmessage = (event) => {
  const message = JSON.parse(event.data);
  console.log('Update:', message);
};
```

---

## 🎯 Flujo Completo

```bash
# 1. Login
TOKEN=$(curl -s -X POST ${BASE_URL}/auth/login \
  -H "Content-Type: application/json" \
  -d '{"email":"admin@logistica.com","password":"Admin2024!"}' \
  | jq -r '.token')

# 2. Crear paquete
PACKAGE_ID=$(curl -s -X POST ${BASE_URL}/packages \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"descriptionContent":"Test","weight":1}' \
  | jq -r '.package.id')

# 3. Crear orden
ORDER_ID=$(curl -s -X POST ${BASE_URL}/orders \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"typeService\":\"Express\",\"packageIDs\":[${PACKAGE_ID}]}" \
  | jq -r '.order.id')

# 4. Asignar conductor
curl -X PUT ${BASE_URL}/orders/${ORDER_ID}/assign \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"driverId":1,"vehicleId":1}'
```

---

**Última actualización:** 2024-11-24
