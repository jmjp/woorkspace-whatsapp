package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/config"
	"github.com/jmjp/woorkspace-whatsapp/internal/store"
	"github.com/jmjp/woorkspace-whatsapp/internal/wa"
)

// fakeWhatsApp implementa api.WhatsApp com comportamento previsível.
type fakeWhatsApp struct {
	mu     sync.Mutex
	sent   []wa.SendResult
	media  []wa.MediaInput
	checks []wa.CheckResult
	snap   wa.Snapshot
	err    error
}

func (f *fakeWhatsApp) Snapshot() wa.Snapshot { return f.snap }

func (f *fakeWhatsApp) BeginPairing() error { return f.err }

func (f *fakeWhatsApp) PairPhone(_ context.Context, phone string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if phone == "" {
		return "", &wa.OpError{Kind: wa.KindInvalidInput, Message: "telefone vazio"}
	}
	return "AB12CD34", nil
}

func (f *fakeWhatsApp) Logout(context.Context) error { return f.err }

func (f *fakeWhatsApp) SendText(_ context.Context, to, text string) (wa.SendResult, error) {
	if f.err != nil {
		return wa.SendResult{}, f.err
	}
	if strings.TrimSpace(to) == "" || strings.TrimSpace(text) == "" {
		return wa.SendResult{}, &wa.OpError{Kind: wa.KindInvalidInput, Message: "destino e texto são obrigatórios"}
	}
	result := wa.SendResult{
		ID:        "wamid-" + to,
		To:        to,
		ChatJID:   to + "@s.whatsapp.net",
		Phone:     to,
		Type:      "text",
		Status:    "sent",
		Timestamp: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
	}
	f.mu.Lock()
	f.sent = append(f.sent, result)
	f.mu.Unlock()
	return result, nil
}

func (f *fakeWhatsApp) SendLink(ctx context.Context, to string, in wa.LinkInput) (wa.SendResult, error) {
	return f.SendText(ctx, to, in.URL)
}

func (f *fakeWhatsApp) SendMedia(_ context.Context, to string, in wa.MediaInput) (wa.SendResult, error) {
	if f.err != nil {
		return wa.SendResult{}, f.err
	}
	f.mu.Lock()
	f.media = append(f.media, in)
	f.mu.Unlock()
	return wa.SendResult{ID: "media-1", To: to, ChatJID: to + "@s.whatsapp.net", Type: in.Type, Status: "sent",
		Timestamp: time.Now().UTC()}, nil
}

func (f *fakeWhatsApp) CheckNumbers(context.Context, []string) ([]wa.CheckResult, error) {
	return f.checks, f.err
}

func newTestServer(t *testing.T) (*httptest.Server, *fakeWhatsApp, *store.Store) {
	t.Helper()
	gatewayStore, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatalf("abrir store: %v", err)
	}
	t.Cleanup(func() { _ = gatewayStore.Close() })
	fake := &fakeWhatsApp{
		snap: wa.Snapshot{State: wa.StateConnected, Connected: true, LoggedIn: true, Phone: "5511999998888"},
	}
	cfg := config.Config{
		APIKeys:       []string{"test-key-1234567890"},
		RatePerMinute: 10000,
		MaxBulkItems:  3,
		MaxMediaBytes: 1 << 20,
		MaxTextChars:  16000,
	}
	server := New(Options{
		Config:    cfg,
		WhatsApp:  fake,
		Store:     gatewayStore,
		OpenAPI:   OpenAPIDocument(),
		StartedAt: time.Now(),
		Version:   "test",
	})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return httpServer, fake, gatewayStore
}

func doJSON(t *testing.T, method, url, key, body string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("montar request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("executar request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	payload := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("resposta não é JSON (%d): %s", resp.StatusCode, string(raw))
		}
	}
	return resp.StatusCode, payload
}

func TestAuthIsRequired(t *testing.T) {
	srv, _, _ := newTestServer(t)

	status, payload := doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "", "")
	if status != http.StatusUnauthorized {
		t.Fatalf("sem chave: status %d, quer 401", status)
	}
	errorBody, _ := payload["error"].(map[string]any)
	if errorBody["code"] != CodeUnauthorized {
		t.Fatalf("código inesperado: %v", errorBody)
	}

	status, _ = doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "chave-errada-123456", "")
	if status != http.StatusUnauthorized {
		t.Fatalf("chave errada: status %d, quer 401", status)
	}

	status, payload = doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "test-key-1234567890", "")
	if status != http.StatusOK {
		t.Fatalf("chave certa: status %d, quer 200", status)
	}
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		t.Fatalf("esperava envelope data: %v", payload)
	}
	whatsapp, _ := data["whatsapp"].(map[string]any)
	if whatsapp["state"] != string(wa.StateConnected) {
		t.Fatalf("estado inesperado: %v", whatsapp)
	}
}

func TestBearerAuthAndPublicRoutes(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer test-key-1234567890")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer: status %d, quer 200", resp.StatusCode)
	}

	for _, path := range []string{"/healthz", "/readyz"} {
		status, _ := doJSON(t, http.MethodGet, srv.URL+path, "", "")
		if status != http.StatusOK {
			t.Fatalf("%s: status %d, quer 200", path, status)
		}
	}
	for _, path := range []string{"/openapi.yaml", "/ui"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d, quer 200", path, resp.StatusCode)
		}
	}
}

func TestSendText(t *testing.T) {
	srv, fake, _ := newTestServer(t)
	status, payload := doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/text", "test-key-1234567890",
		`{"to":"5511999998888","text":"Seu boleto vence amanhã"}`)
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["id"] != "wamid-5511999998888" {
		t.Fatalf("id inesperado: %v", data)
	}
	if len(fake.sent) != 1 {
		t.Fatalf("esperava 1 envio, veio %d", len(fake.sent))
	}

	// Validação: texto vazio responde 422 com código estável.
	status, payload = doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/text", "test-key-1234567890",
		`{"to":"5511999998888","text":""}`)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("texto vazio: status %d, quer 422", status)
	}
	errorBody, _ := payload["error"].(map[string]any)
	if errorBody["code"] != CodeValidation {
		t.Fatalf("código inesperado: %v", errorBody)
	}

	// Campo desconhecido é rejeitado (evita typo silencioso na automação).
	status, _ = doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/text", "test-key-1234567890",
		`{"to":"5511999998888","text":"oi","quoted":true}`)
	if status != http.StatusBadRequest {
		t.Fatalf("campo desconhecido: status %d, quer 400", status)
	}
}

func TestSendMediaArtifactURL(t *testing.T) {
	srv, fake, _ := newTestServer(t)
	status, payload := doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/media", "test-key-1234567890",
		`{"to":"5511999998888","type":"document","artifact_url":"https://files.example.com/relatorio.html","filename":"relatorio.html"}`)
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, payload)
	}
	if len(fake.media) != 1 {
		t.Fatalf("esperava 1 mídia, veio %d", len(fake.media))
	}
	// artifact_url é alias de url: o envio usa a URL injetada pela entrega de
	// artefato do woorkspace.
	if fake.media[0].URL != "https://files.example.com/relatorio.html" {
		t.Fatalf("URL usada = %q", fake.media[0].URL)
	}
	if fake.media[0].Filename != "relatorio.html" {
		t.Fatalf("filename = %q", fake.media[0].Filename)
	}
}

func TestSendMediaInlineContent(t *testing.T) {
	srv, fake, _ := newTestServer(t)
	// Formato usado por automação que gera um resumo e envia como documento:
	// `content` inline, sem `type` (o default do contrato é document).
	status, payload := doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/media", "test-key-1234567890",
		`{"to":"5511999998888","content":"<h1>Resumo diário</h1>","filename":"resumo-diario.html","mimetype":"text/html","caption":"Resumo diário"}`)
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, payload)
	}
	if len(fake.media) != 1 {
		t.Fatalf("esperava 1 mídia, veio %d", len(fake.media))
	}
	media := fake.media[0]
	if media.Type != "document" {
		t.Fatalf("tipo default = %q, quer document", media.Type)
	}
	if media.Filename != "resumo-diario.html" || media.MIMEType != "text/html" {
		t.Fatalf("metadados inesperados: %+v", media)
	}
	decoded, err := base64.StdEncoding.DecodeString(media.Base64)
	if err != nil {
		t.Fatalf("base64 inválido: %v", err)
	}
	if string(decoded) != "<h1>Resumo diário</h1>" {
		t.Fatalf("conteúdo = %q", string(decoded))
	}
}

func TestSendBulkLimits(t *testing.T) {
	srv, fake, _ := newTestServer(t)
	body := `{"messages":[{"to":"1","text":"a"},{"to":"2","text":"b"}],"interval_ms":50}`
	status, payload := doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/bulk", "test-key-1234567890", body)
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["sent"].(float64) != 2 {
		t.Fatalf("esperava 2 enviadas: %v", data)
	}
	if len(fake.sent) != 2 {
		t.Fatalf("esperava 2 envios no fake, veio %d", len(fake.sent))
	}

	tooMany := `{"messages":[{"to":"1","text":"a"},{"to":"2","text":"b"},{"to":"3","text":"c"},{"to":"4","text":"d"}]}`
	status, payload = doJSON(t, http.MethodPost, srv.URL+"/api/v1/messages/bulk", "test-key-1234567890", tooMany)
	if status != http.StatusBadRequest {
		t.Fatalf("acima do limite: status %d, quer 400 (%v)", status, payload)
	}
}

func TestWebhookTestRequiresConfig(t *testing.T) {
	srv, _, _ := newTestServer(t)
	status, payload := doJSON(t, http.MethodPost, srv.URL+"/api/v1/webhooks/test", "test-key-1234567890", "")
	if status != http.StatusConflict {
		t.Fatalf("sem webhook configurado: status %d, quer 409", status)
	}
	errorBody, _ := payload["error"].(map[string]any)
	if errorBody["code"] != CodeConflict {
		t.Fatalf("código inesperado: %v", errorBody)
	}
}

func TestInboxAndMessageDetail(t *testing.T) {
	srv, _, gatewayStore := newTestServer(t)
	ctx := context.Background()
	if err := gatewayStore.SaveMessage(ctx, store.Message{
		ID: "in-1", Direction: store.DirectionIn, ChatJID: "5511888887777@s.whatsapp.net",
		ChatPhone: "5511888887777", SenderPhone: "5511888887777", Type: "text", Text: "oi",
		Status: store.StatusReceived, WATimestamp: time.Now().UTC(), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	status, payload := doJSON(t, http.MethodGet, srv.URL+"/api/v1/inbox?limit=10", "test-key-1234567890", "")
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["count"].(float64) != 1 {
		t.Fatalf("esperava 1 mensagem: %v", data)
	}

	status, payload = doJSON(t, http.MethodGet, srv.URL+"/api/v1/messages/in-1", "test-key-1234567890", "")
	if status != http.StatusOK {
		t.Fatalf("detalhe: status %d: %v", status, payload)
	}
	status, _ = doJSON(t, http.MethodGet, srv.URL+"/api/v1/messages/nao-existe", "test-key-1234567890", "")
	if status != http.StatusNotFound {
		t.Fatalf("mensagem inexistente: status %d, quer 404", status)
	}
}

func TestOpenAPIDocument(t *testing.T) {
	srv, _, _ := newTestServer(t)
	resp, err := http.Get(srv.URL + "/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	text := string(raw)
	if !strings.Contains(text, "openapi: 3.0.3") {
		t.Fatalf("documento OpenAPI inesperado: %s", text[:min(len(text), 120)])
	}
	for _, operation := range []string{"send_text", "send_media", "send_bulk", "check_number", "list_inbox"} {
		if !strings.Contains(text, "operationId: "+operation) {
			t.Fatalf("operação %s ausente do OpenAPI", operation)
		}
	}
}

func TestRateLimit(t *testing.T) {
	gatewayStore, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer gatewayStore.Close()
	server := New(Options{
		Config: config.Config{APIKeys: []string{"test-key-1234567890"}, RatePerMinute: 2},
		Store:  gatewayStore, WhatsApp: &fakeWhatsApp{}, OpenAPI: OpenAPIDocument(),
	})
	srv := httptest.NewServer(server.Handler())
	defer srv.Close()

	doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "test-key-1234567890", "")
	doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "test-key-1234567890", "")
	status, payload := doJSON(t, http.MethodGet, srv.URL+"/api/v1/status", "test-key-1234567890", "")
	if status != http.StatusTooManyRequests {
		t.Fatalf("esperava 429, veio %d (%v)", status, payload)
	}
}
