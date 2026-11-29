// Package config carrega a configuração do gateway a partir de variáveis de
// ambiente. Nada aqui toca rede ou disco: só lê, valida e devolve valores
// prontos para uso, para que o `main` falhe cedo (e com mensagem clara) quando
// faltar um segredo obrigatório.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config é o contrato de ambiente do gateway.
type Config struct {
	// Addr é o endereço HTTP de escuta (ex.: ":8080").
	Addr string
	// DataDir guarda a sessão do WhatsApp e o banco do gateway.
	DataDir string
	// APIKeys são as chaves aceitas no header X-API-Key / Authorization Bearer.
	APIKeys []string
	// LogLevel é debug|info|warn|error.
	LogLevel string
	// PublicBaseURL é a URL pública usada no OpenAPI e na documentação.
	PublicBaseURL string
	// Version é injetada no build (-ldflags "-X main.version=...").
	Version string

	// WhatsAppDB e GatewayDB são os arquivos SQLite.
	WhatsAppDB string
	GatewayDB  string

	// AutoPair inicia o fluxo de QR automaticamente quando não há sessão.
	AutoPair bool

	// WebhookURL/WebhookSecret configuram a entrega de eventos para o
	// woorkspace (módulo de webhooks de entrada).
	WebhookURL    string
	WebhookSecret string
	// WebhookHeaders são cabeçalhos extras enviados em cada entrega. É assim
	// que o gateway apresenta a chave X-Woo-Key do receptor do woorkspace.
	WebhookHeaders map[string]string
	// WebhookEvents lista os tipos de evento entregues automaticamente.
	// O padrão é só "message.received": incluir "message.receipt" por padrão
	// realimenta regras que respondem à mensagem (cada resposta gera recibo,
	// o recibo vira webhook e a regra responde de novo — loop infinito).
	WebhookEvents []string

	// Limites de payload/uso.
	MaxMediaBytes int64
	MaxTextChars  int
	MaxBulkItems  int
	RatePerMinute int
	SendTimeout   time.Duration
	MediaTimeout  time.Duration

	// AllowHTTPMedia libera o download de mídia por http:// (só para testes).
	AllowHTTPMedia bool
}

// ErrMissingAPIKeys é devolvido quando o gateway subiria sem autenticação.
var ErrMissingAPIKeys = errors.New("config: GATEWAY_API_KEYS é obrigatório (ao menos uma chave com 16+ caracteres)")

// Load lê o ambiente e valida o resultado.
func Load() (Config, error) {
	dataDir := filepath.Clean(env("GATEWAY_DATA_DIR", "./data"))

	cfg := Config{
		Addr:           env("GATEWAY_ADDR", ":8080"),
		DataDir:        dataDir,
		LogLevel:       strings.ToLower(env("GATEWAY_LOG_LEVEL", "info")),
		PublicBaseURL:  strings.TrimRight(env("GATEWAY_PUBLIC_BASE_URL", ""), "/"),
		Version:        env("GATEWAY_VERSION", "dev"),
		WhatsAppDB:     env("GATEWAY_WHATSAPP_DB", filepath.Join(dataDir, "whatsmeow.db")),
		GatewayDB:      env("GATEWAY_DB", filepath.Join(dataDir, "gateway.db")),
		AutoPair:       envBool("GATEWAY_AUTO_PAIR", true),
		WebhookURL:     strings.TrimSpace(env("GATEWAY_WEBHOOK_URL", "")),
		WebhookSecret:  env("GATEWAY_WEBHOOK_SECRET", ""),
		MaxMediaBytes:  envInt64("GATEWAY_MAX_MEDIA_BYTES", 16<<20),
		MaxTextChars:   envInt("GATEWAY_MAX_TEXT_CHARS", 16000),
		MaxBulkItems:   envInt("GATEWAY_MAX_BULK_ITEMS", 50),
		RatePerMinute:  envInt("GATEWAY_RATE_PER_MINUTE", 240),
		SendTimeout:    envDuration("GATEWAY_SEND_TIMEOUT", 20*time.Second),
		MediaTimeout:   envDuration("GATEWAY_MEDIA_TIMEOUT", 45*time.Second),
		AllowHTTPMedia: envBool("GATEWAY_ALLOW_HTTP_MEDIA", false),
	}

	keys, err := parseKeys(env("GATEWAY_API_KEYS", ""))
	if err != nil {
		return Config{}, err
	}
	cfg.APIKeys = keys

	headers, err := parseHeaders(env("GATEWAY_WEBHOOK_HEADERS", ""))
	if err != nil {
		return Config{}, err
	}
	cfg.WebhookHeaders = headers

	events, err := parseEvents(env("GATEWAY_WEBHOOK_EVENTS", DefaultWebhookEvents))
	if err != nil {
		return Config{}, err
	}
	cfg.WebhookEvents = events

	if cfg.PublicBaseURL != "" {
		parsed, err := url.Parse(cfg.PublicBaseURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return Config{}, fmt.Errorf("config: GATEWAY_PUBLIC_BASE_URL inválida: %q", cfg.PublicBaseURL)
		}
	}
	if cfg.WebhookURL != "" {
		parsed, err := url.Parse(cfg.WebhookURL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return Config{}, fmt.Errorf("config: GATEWAY_WEBHOOK_URL inválida: %q", cfg.WebhookURL)
		}
		if cfg.WebhookSecret == "" {
			return Config{}, errors.New("config: GATEWAY_WEBHOOK_SECRET é obrigatório quando GATEWAY_WEBHOOK_URL está definido")
		}
	}
	if cfg.MaxMediaBytes <= 0 || cfg.MaxMediaBytes > 64<<20 {
		return Config{}, fmt.Errorf("config: GATEWAY_MAX_MEDIA_BYTES fora da faixa 1..67108864: %d", cfg.MaxMediaBytes)
	}
	if cfg.SendTimeout <= 0 || cfg.SendTimeout > 60*time.Second {
		return Config{}, fmt.Errorf("config: GATEWAY_SEND_TIMEOUT fora da faixa 1s..60s: %s", cfg.SendTimeout)
	}
	return cfg, nil
}

// parseKeys separa, valida e deduplica as chaves de API.
func parseKeys(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, ErrMissingAPIKeys
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		key := strings.TrimSpace(part)
		if key == "" {
			continue
		}
		if len(key) < 16 {
			return nil, fmt.Errorf("config: chave de API curta demais (mínimo 16 caracteres): %q", mask(key))
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil, ErrMissingAPIKeys
	}
	return out, nil
}

// DefaultWebhookEvents é o filtro padrão de eventos do webhook de saída. Só a
// mensagem recebida é entregue; recibos e mudanças de conexão ficam desligados
// para não realimentar uma regra de resposta (cada resposta gera recibo).
const DefaultWebhookEvents = "message.received"

// KnownWebhookEvents são os tipos que o gateway produz além do webhook.test
// (sempre entregue, porque é um teste explícito).
var KnownWebhookEvents = map[string]struct{}{
	"message.received":   {},
	"message.receipt":    {},
	"connection.updated": {},
}

// parseEvents valida a lista separada por vírgula de GATEWAY_WEBHOOK_EVENTS.
func parseEvents(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = DefaultWebhookEvents
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 3)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		if _, ok := KnownWebhookEvents[name]; !ok {
			return nil, fmt.Errorf("config: evento de webhook desconhecido em GATEWAY_WEBHOOK_EVENTS: %q (use message.received, message.receipt, connection.updated)", name)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		out = []string{"message.received"}
	}
	return out, nil
}

func mask(key string) string {
	if len(key) <= 4 {
		return "****"
	}
	return key[:2] + "****" + key[len(key)-2:]
}

// headerNameRe segue a gramática de token do RFC 7230.
var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_` + "`" + `|~-]{1,64}$`)

// forbiddenWebhookHeaders não podem ser sobrescritos: mudariam a assinatura, o
// enquadramento ou o roteamento da entrega.
var forbiddenWebhookHeaders = map[string]struct{}{
	"host": {}, "content-length": {}, "connection": {}, "transfer-encoding": {},
	"content-type": {}, "user-agent": {}, "x-woo-signature": {}, "x-woo-timestamp": {},
	"x-woo-event": {}, "x-woo-delivery": {},
}

// parseHeaders aceita "Nome=Valor" separados por vírgula ou quebra de linha.
// É o mecanismo para enviar a chave X-Woo-Key exigida pelo receptor de webhooks
// de entrada do woorkspace.
func parseHeaders(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make(map[string]string)
	for _, entry := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	}) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, value, found := strings.Cut(entry, "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !found || name == "" || value == "" {
			return nil, fmt.Errorf("config: GATEWAY_WEBHOOK_HEADERS inválido em %q (use Nome=Valor)", entry)
		}
		if !headerNameRe.MatchString(name) {
			return nil, fmt.Errorf("config: nome de header inválido em GATEWAY_WEBHOOK_HEADERS: %q", name)
		}
		if _, forbidden := forbiddenWebhookHeaders[strings.ToLower(name)]; forbidden {
			return nil, fmt.Errorf("config: header %q não pode ser sobrescrito", name)
		}
		out[name] = value
	}
	return out, nil
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	value, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on", "sim":
		return true
	case "0", "false", "no", "off", "nao", "não":
		return false
	default:
		return fallback
	}
}

func envInt(name string, fallback int) int {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return parsed
}

func envInt64(name string, fallback int64) int64 {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func envDuration(name string, fallback time.Duration) time.Duration {
	value, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return parsed
}
