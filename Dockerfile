# syntax=docker/dockerfile:1

# ---- build ---------------------------------------------------------------
# Imagem de build fixa a versão do Go usada no CI/local. CGO fica desligado: o
# SQLite é o modernc.org/sqlite (puro Go), então o binário é estático.
FROM golang:1.27-alpine AS build

WORKDIR /src

# CA/tz não são necessários para compilar, mas `go mod download` usa HTTPS.
RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/whatsapp-gateway ./cmd/whatsapp-gateway

# ---- runtime -------------------------------------------------------------
FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S gateway \
    && adduser -S -G gateway -h /data gateway \
    && mkdir -p /data \
    && chown gateway:gateway /data

WORKDIR /app
COPY --from=build /out/whatsapp-gateway /app/whatsapp-gateway

# O volume nomeado herda o dono deste diretório na primeira criação.
VOLUME ["/data"]

ENV GATEWAY_ADDR=:8080 \
    GATEWAY_DATA_DIR=/data \
    GATEWAY_LOG_LEVEL=info

USER gateway
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/app/whatsapp-gateway"]
