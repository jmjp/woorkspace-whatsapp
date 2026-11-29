# Comandos de desenvolvimento e verificação do woorkspace-whatsapp.
#
# O alvo `integration-verify` exige o checkout do woorkspace-backend ao lado
# (../wkspace/woorkspace-backend) porque roda o MESMO lint do módulo de
# integrações sobre o OpenAPI e o manifesto deste repositório.

BINARY      := bin/whatsapp-gateway
VERSION     ?= dev
GO          ?= go
WOORKSPACE  ?= ../wkspace/woorkspace-backend
LDFLAGS     := -s -w -X main.version=$(VERSION)

.PHONY: help build test vet fmt run tidy docker-build compose-up integration-verify clean

help:
	@echo "build             compila bin/whatsapp-gateway"
	@echo "test              roda go test ./..."
	@echo "vet               roda go vet ./..."
	@echo "fmt               gofmt -w nos pacotes"
	@echo "run               roda local com .env (requer GATEWAY_API_KEYS)"
	@echo "docker-build      build da imagem linux/amd64"
	@echo "compose-up        docker compose up -d --build"
	@echo "integration-verify valida OpenAPI + manifesto com o lint do woorkspace"

build:
	$(GO) build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/whatsapp-gateway

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

run:
	$(GO) run ./cmd/whatsapp-gateway

tidy:
	$(GO) mod tidy

docker-build:
	docker build --platform linux/amd64 -t woorkspace-whatsapp:$(VERSION) --build-arg VERSION=$(VERSION) .

compose-up:
	docker compose up -d --build

# Roda o importador/lint real do módulo de integrações do woorkspace contra os
# artefatos deste repositório. Falha se o OpenAPI ou o manifesto deixarem de
# ser aceitos (ex.: operação nova sem schema).
integration-verify:
	mkdir -p "$(WOORKSPACE)/tools/openapi-check"
	cp ops/woorkspace-lint/main.go.txt "$(WOORKSPACE)/tools/openapi-check/main.go"
	cd "$(WOORKSPACE)" && go run ./tools/openapi-check \
		-doc ../../woorkspace-whatsapp/internal/api/openapi.yaml \
		-out /tmp/woorkspace-whatsapp-manifest.json \
		-manifest ../woorkspace-whatsapp/integrations/woorkspace-integration.json \
		-samples ../woorkspace-whatsapp/ops/samples.json
	rm -rf "$(WOORKSPACE)/tools/openapi-check"

clean:
	rm -rf bin coverage.out
