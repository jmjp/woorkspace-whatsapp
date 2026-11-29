package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-de-teste-1234567890")
	t.Setenv("GATEWAY_DATA_DIR", "./dados")
	t.Setenv("GATEWAY_DB", "")
	t.Setenv("GATEWAY_WHATSAPP_DB", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Fatalf("addr padrão: %q", cfg.Addr)
	}
	if len(cfg.APIKeys) != 1 || cfg.APIKeys[0] != "chave-de-teste-1234567890" {
		t.Fatalf("chaves inesperadas: %v", cfg.APIKeys)
	}
	if !strings.HasSuffix(cfg.GatewayDB, "gateway.db") {
		t.Fatalf("caminho do banco inesperado: %q", cfg.GatewayDB)
	}
	if !cfg.AutoPair {
		t.Fatal("AutoPair deveria vir ligado por padrão")
	}
}

func TestLoadRequiresAPIKeys(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro sem API keys")
	}
}

func TestLoadRejectsShortKey(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "curta")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro para chave curta")
	}
}

func TestLoadParsesMultipleKeys(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-um-1234567890, chave-dois-1234567890 ,chave-um-1234567890")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if len(cfg.APIKeys) != 2 {
		t.Fatalf("esperava 2 chaves únicas, veio %v", cfg.APIKeys)
	}
}

func TestWebhookNeedsSecret(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-de-teste-1234567890")
	t.Setenv("GATEWAY_WEBHOOK_URL", "https://api.woorkspace.com.br/hooks/abc")
	t.Setenv("GATEWAY_WEBHOOK_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro de webhook sem segredo")
	}
	t.Setenv("GATEWAY_WEBHOOK_SECRET", "segredo")
	if _, err := Load(); err != nil {
		t.Fatalf("erro inesperado com segredo: %v", err)
	}
}

func TestWebhookHeaders(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-de-teste-1234567890")
	t.Setenv("GATEWAY_WEBHOOK_URL", "https://api.woorkspace.com.br/hooks/abc")
	t.Setenv("GATEWAY_WEBHOOK_SECRET", "segredo")
	t.Setenv("GATEWAY_WEBHOOK_HEADERS", "X-Woo-Key=whk_abc123,X-App=woorkspace")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if cfg.WebhookHeaders["X-Woo-Key"] != "whk_abc123" || cfg.WebhookHeaders["X-App"] != "woorkspace" {
		t.Fatalf("headers inesperados: %v", cfg.WebhookHeaders)
	}

	// Não pode sobrescrever o header que carrega a assinatura.
	t.Setenv("GATEWAY_WEBHOOK_HEADERS", "X-Woo-Signature=forjado")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro ao sobrescrever X-Woo-Signature")
	}
	t.Setenv("GATEWAY_WEBHOOK_HEADERS", "header-sem-valor")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro para entrada sem Nome=Valor")
	}
}

func TestWebhookEventsFilter(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-de-teste-1234567890")

	// Padrão: só message.received (recibos ficam de fora para não criar loop).
	cfg, err := Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if len(cfg.WebhookEvents) != 1 || cfg.WebhookEvents[0] != "message.received" {
		t.Fatalf("eventos padrão inesperados: %v", cfg.WebhookEvents)
	}

	t.Setenv("GATEWAY_WEBHOOK_EVENTS", "message.received, message.receipt")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if len(cfg.WebhookEvents) != 2 {
		t.Fatalf("eventos inesperados: %v", cfg.WebhookEvents)
	}

	t.Setenv("GATEWAY_WEBHOOK_EVENTS", "message.pirata")
	if _, err := Load(); err == nil {
		t.Fatal("esperava erro para evento desconhecido")
	}
}

func TestDurationAndBoolParsing(t *testing.T) {
	t.Setenv("GATEWAY_API_KEYS", "chave-de-teste-1234567890")
	t.Setenv("GATEWAY_SEND_TIMEOUT", "7s")
	t.Setenv("GATEWAY_AUTO_PAIR", "false")
	t.Setenv("GATEWAY_MAX_MEDIA_BYTES", "1048576")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if cfg.SendTimeout != 7*time.Second {
		t.Fatalf("timeout: %s", cfg.SendTimeout)
	}
	if cfg.AutoPair {
		t.Fatal("AutoPair deveria ser false")
	}
	if cfg.MaxMediaBytes != 1048576 {
		t.Fatalf("max media: %d", cfg.MaxMediaBytes)
	}
}
