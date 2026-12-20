# Etapa 1: Build
FROM golang:1.25-alpine AS builder
WORKDIR /app

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/protrack-api .

# Etapa 2: Runtime endurecido (non-root + TLS CA certs + healthcheck)
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -S protrack && adduser -S protrack -G protrack

WORKDIR /app
COPY --from=builder /app/protrack-api /app/protrack-api
RUN mkdir -p /app/uploads && chown -R protrack:protrack /app

USER protrack
EXPOSE 8080

HEALTHCHECK --interval=20s --timeout=5s --start-period=15s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health || exit 1

CMD ["/app/protrack-api"]
