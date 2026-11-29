package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/config"
	"github.com/jmjp/woorkspace-whatsapp/internal/store"
	"github.com/jmjp/woorkspace-whatsapp/internal/wa"
	"github.com/jmjp/woorkspace-whatsapp/internal/webhook"
)

// WhatsApp é o subconjunto do gerenciador que a API usa (permite fake em teste).
type WhatsApp interface {
	Snapshot() wa.Snapshot
	BeginPairing() error
	PairPhone(ctx context.Context, phone string) (string, error)
	Logout(ctx context.Context) error
	SendText(ctx context.Context, to, text string) (wa.SendResult, error)
	SendLink(ctx context.Context, to string, in wa.LinkInput) (wa.SendResult, error)
	SendMedia(ctx context.Context, to string, in wa.MediaInput) (wa.SendResult, error)
	CheckNumbers(ctx context.Context, phones []string) ([]wa.CheckResult, error)
}

// Options reúne as dependências do servidor HTTP.
type Options struct {
	Config      config.Config
	WhatsApp    WhatsApp
	Store       *store.Store
	Webhook     *webhook.Dispatcher
	OpenAPI     []byte
	Log         *slog.Logger
	StartedAt   time.Time
	// Version é exposta em /api/v1/status.
	Version string
}

// Server monta o handler HTTP do gateway.
type Server struct {
	cfg       config.Config
	wa        WhatsApp
	store     *store.Store
	webhook   *webhook.Dispatcher
	openapi   []byte
	log       *slog.Logger
	startedAt time.Time
	version   string
	limiter   *rateLimiter
	ui        []byte
}

// New cria o servidor.
func New(opts Options) *Server {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	started := opts.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	return &Server{
		cfg:       opts.Config,
		wa:        opts.WhatsApp,
		store:     opts.Store,
		webhook:   opts.Webhook,
		openapi:   opts.OpenAPI,
		log:       log,
		startedAt: started,
		version:   opts.Version,
		limiter:   newRateLimiter(opts.Config.RatePerMinute),
		ui:        dashboardHTML,
	}
}

// Handler devolve o http.Handler com todas as rotas e middlewares.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Saúde (público; usado pelo healthcheck do container).
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)

	// Documento OpenAPI (público: é o que se importa no woorkspace).
	mux.HandleFunc("GET /openapi.yaml", s.serveOpenAPI)
	mux.HandleFunc("GET /api/v1/openapi.yaml", s.serveOpenAPI)

	// UI de pareamento e testes manuais.
	mux.HandleFunc("GET /", s.serveUI)
	mux.HandleFunc("GET /ui", s.serveUI)
	mux.HandleFunc("GET /ui/", s.serveUI)

	// Status e pareamento.
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("GET /api/v1/pairing", s.pairingStatus)
	mux.HandleFunc("POST /api/v1/pairing/start", s.startPairing)
	mux.HandleFunc("POST /api/v1/pairing/phone", s.pairByPhone)
	mux.HandleFunc("POST /api/v1/pairing/logout", s.logout)

	// Mensagens.
	mux.HandleFunc("POST /api/v1/messages/text", s.sendText)
	mux.HandleFunc("POST /api/v1/messages/link", s.sendLink)
	mux.HandleFunc("POST /api/v1/messages/media", s.sendMedia)
	mux.HandleFunc("POST /api/v1/messages/bulk", s.sendBulk)
	mux.HandleFunc("GET /api/v1/messages/{id}", s.messageDetail)

	// Contatos e inbox.
	mux.HandleFunc("GET /api/v1/contacts/check", s.checkNumbers)
	mux.HandleFunc("GET /api/v1/inbox", s.inbox)

	// Webhook de saída (teste manual).
	mux.HandleFunc("POST /api/v1/webhooks/test", s.webhookTest)

	var handler http.Handler = mux
	handler = s.authenticate(handler)
	handler = s.rateLimit(handler)
	handler = s.logRequests(handler)
	handler = s.recoverPanic(handler)
	handler = s.withRequestID(handler)
	return handler
}

// isPublicPath lista as rotas que dispensam API key.
func isPublicPath(path string) bool {
	switch path {
	case "/healthz", "/readyz", "/openapi.yaml", "/api/v1/openapi.yaml":
		return true
	}
	return path == "/" || path == "/ui" || strings.HasPrefix(path, "/ui/")
}

// withRequestID injeta um id curto em cada requisição.
func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 64 {
			id = newRequestID()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

type requestIDKey struct{}

func requestIDFrom(ctx context.Context) string {
	if value, ok := ctx.Value(requestIDKey{}).(string); ok {
		return value
	}
	return ""
}

// authenticate exige X-API-Key ou Authorization: Bearer nas rotas privadas.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicPath(r.URL.Path) || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		key := apiKeyFrom(r)
		if !s.validKey(key) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="woorkspace-whatsapp"`)
			writeError(w, r, http.StatusUnauthorized, CodeUnauthorized,
				"API key ausente ou inválida (use X-API-Key ou Authorization: Bearer)", nil)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiKeyKey{}, key)))
	})
}

type apiKeyKey struct{}

func apiKeyFrom(r *http.Request) string {
	if value := strings.TrimSpace(r.Header.Get("X-API-Key")); value != "" {
		return value
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) > 7 && strings.EqualFold(authorization[:7], "Bearer ") {
		return strings.TrimSpace(authorization[7:])
	}
	return ""
}

// validKey compara em tempo constante contra todas as chaves configuradas.
func (s *Server) validKey(candidate string) bool {
	if candidate == "" || len(s.cfg.APIKeys) == 0 {
		return false
	}
	candidateDigest := sha256.Sum256([]byte(candidate))
	valid := 0
	for _, key := range s.cfg.APIKeys {
		keyDigest := sha256.Sum256([]byte(key))
		if subtle.ConstantTimeCompare(candidateDigest[:], keyDigest[:]) == 1 {
			valid = 1
		}
	}
	return valid == 1
}

// rateLimit aplica o limite global e por chave.
func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		ok, wait := s.limiter.Allow()
		if ok {
			if key := apiKeyFrom(r); key != "" {
				ok, wait = s.limiter.AllowKey(key)
			}
		}
		if !ok {
			w.Header().Set("Retry-After", retrySeconds(wait))
			writeError(w, r, http.StatusTooManyRequests, CodeRateLimited,
				"limite de requisições por minuto excedido", map[string]any{"retry_after_s": int(wait.Seconds()) + 1})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// statusWriter captura o status para o log.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	written, err := w.ResponseWriter.Write(data)
	w.bytes += written
	return written, err
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		writer := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(writer, r)
		if isPublicPath(r.URL.Path) && r.URL.Path == "/healthz" {
			return // healthcheck a cada 30s não polui o log
		}
		s.log.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", writer.status,
			"bytes", writer.bytes,
			"duration_ms", time.Since(started).Milliseconds(),
			"request_id", requestIDFrom(r.Context()),
			"remote", clientIP(r),
		)
	})
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.log.Error("panic no handler HTTP", "panic", recovered, "path", r.URL.Path,
					"request_id", requestIDFrom(r.Context()))
				writeError(w, r, http.StatusInternalServerError, CodeInternal, "erro interno do gateway", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		if idx := strings.IndexByte(forwarded, ','); idx > 0 {
			return strings.TrimSpace(forwarded[:idx])
		}
		return strings.TrimSpace(forwarded)
	}
	return r.RemoteAddr
}

func newRequestID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "req-" + time.Now().Format("150405.000000")
	}
	return "req_" + hex.EncodeToString(raw[:])
}
