package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/store"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatalf("abrir store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSignMatchesIndependentHMAC(t *testing.T) {
	secret := "segredo-do-webhook"
	timestamp := "1700000000"
	payload := []byte(`{"event":"message.received"}`)

	signature := Sign(secret, timestamp, payload)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if signature != expected {
		t.Fatalf("assinatura %q, esperada %q", signature, expected)
	}
	if Sign(secret, "1700000001", payload) == signature {
		t.Fatal("timestamp deveria mudar a assinatura (proteção contra replay)")
	}
	if Sign("outro", timestamp, payload) == signature {
		t.Fatal("segredo deveria mudar a assinatura")
	}
}

func TestDeliverSignsAndSucceeds(t *testing.T) {
	var captured struct {
		event     string
		delivery  string
		timestamp string
		signature string
		body      []byte
	}
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.event = r.Header.Get("X-Woo-Event")
		captured.delivery = r.Header.Get("X-Woo-Delivery")
		captured.timestamp = r.Header.Get("X-Woo-Timestamp")
		captured.signature = r.Header.Get("X-Woo-Signature")
		captured.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	secret := "segredo"
	dispatcher := New(Options{Store: newTestStore(t), URL: receiver.URL, Secret: secret})
	payload := []byte(`{"id":"e1","type":"message.received","data":{"text":"oi"}}`)
	item := store.OutboxItem{ID: 1, Event: "message.received", Payload: payload}

	if err := dispatcher.deliver(context.Background(), item); err != nil {
		t.Fatalf("entrega falhou: %v", err)
	}
	if captured.event != "message.received" {
		t.Fatalf("evento inesperado: %q", captured.event)
	}
	if !strings.HasPrefix(captured.signature, "sha256=") {
		t.Fatalf("assinatura sem prefixo: %q", captured.signature)
	}
	if got := "sha256=" + Sign(secret, captured.timestamp, captured.body); got != captured.signature {
		t.Fatalf("assinatura inválida: %q != %q", captured.signature, got)
	}
	if _, err := strconv.ParseInt(captured.timestamp, 10, 64); err != nil {
		t.Fatalf("timestamp não numérico: %q", captured.timestamp)
	}
	if want := deliveryID(payload); captured.delivery != want {
		t.Fatalf("delivery id %q, quer %q", captured.delivery, want)
	}
}

func TestDeliverSendsExtraHeaders(t *testing.T) {
	var captured http.Header
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	dispatcher := New(Options{
		Store:   newTestStore(t),
		URL:     receiver.URL,
		Secret:  "segredo",
		Headers: map[string]string{"X-Woo-Key": "whk_receiver_key"},
	})
	if err := dispatcher.deliver(context.Background(),
		store.OutboxItem{ID: 1, Event: "message.received", Payload: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	// O receptor do woorkspace autentica por X-Woo-Key; a assinatura continua.
	if got := captured.Get("X-Woo-Key"); got != "whk_receiver_key" {
		t.Fatalf("X-Woo-Key = %q", got)
	}
	if !strings.HasPrefix(captured.Get("X-Woo-Signature"), "sha256=") {
		t.Fatalf("assinatura ausente: %q", captured.Get("X-Woo-Signature"))
	}
	if captured.Get("X-Woo-Delivery") == "" {
		t.Fatal("X-Woo-Delivery ausente")
	}
}

func TestDeliverFailsOnNon2xx(t *testing.T) {
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer receiver.Close()

	dispatcher := New(Options{Store: newTestStore(t), URL: receiver.URL, Secret: "x"})
	err := dispatcher.deliver(context.Background(),
		store.OutboxItem{ID: 1, Event: "message.received", Payload: []byte(`{}`)})
	if err == nil {
		t.Fatal("esperava erro para HTTP 500")
	}
}

func TestEnqueueAndDrainEndToEnd(t *testing.T) {
	var deliveries int
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveries++
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	st := newTestStore(t)
	dispatcher := New(Options{Store: st, URL: receiver.URL, Secret: "segredo"})
	ctx := context.Background()
	if err := dispatcher.Enqueue(ctx, "message.received", map[string]any{"text": "oi"}); err != nil {
		t.Fatal(err)
	}
	dispatcher.drain(ctx)
	if deliveries != 1 {
		t.Fatalf("esperava 1 entrega, veio %d", deliveries)
	}
	// Fila deve estar vazia após a entrega.
	due, err := st.DueOutbox(ctx, time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("fila ainda tem itens: %+v", due)
	}
}

func TestEnqueueDisabledDoesNotPersist(t *testing.T) {
	st := newTestStore(t)
	dispatcher := New(Options{Store: st})
	if dispatcher.Enabled() {
		t.Fatal("sem URL o dispatcher deveria estar desligado")
	}
	ctx := context.Background()
	if err := dispatcher.Enqueue(ctx, "message.received", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	due, err := st.DueOutbox(ctx, time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("nada deveria ser enfileirado: %+v", due)
	}
}

func TestEnqueueDefaultFilterBlocksReceipts(t *testing.T) {
	st := newTestStore(t)
	dispatcher := New(Options{Store: st, URL: "https://example.invalid/hooks/x", Secret: "s"})
	ctx := context.Background()

	// message.received é o padrão: enfileira.
	if err := dispatcher.Enqueue(ctx, "message.received", map[string]any{"text": "oi"}); err != nil {
		t.Fatal(err)
	}
	// message.receipt NÃO é enfileirado por padrão (evita loop resposta→recibo).
	if err := dispatcher.Enqueue(ctx, "message.receipt", map[string]any{"ids": []string{"1"}}); err != nil {
		t.Fatal(err)
	}
	// connection.updated também fica fora do padrão.
	if err := dispatcher.Enqueue(ctx, "connection.updated", map[string]any{"state": "connected"}); err != nil {
		t.Fatal(err)
	}
	// webhook.test é entrega explícita: sempre enfileira.
	if err := dispatcher.EnqueueTest(ctx, map[string]any{"message": "teste"}); err != nil {
		t.Fatal(err)
	}

	due, err := st.DueOutbox(ctx, time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	events := make([]string, 0, len(due))
	for _, item := range due {
		events = append(events, item.Event)
	}
	if len(events) != 2 {
		t.Fatalf("esperava 2 eventos enfileirados, veio %v", events)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event] = true
	}
	if !seen["message.received"] || !seen["webhook.test"] {
		t.Fatalf("eventos inesperados: %v", events)
	}
}

func TestEnqueueReceiptOptIn(t *testing.T) {
	st := newTestStore(t)
	dispatcher := New(Options{
		Store: st, URL: "https://example.invalid/hooks/x", Secret: "s",
		Events: []string{"message.received", "message.receipt"},
	})
	ctx := context.Background()
	if err := dispatcher.Enqueue(ctx, "message.receipt", map[string]any{"ids": []string{"1"}}); err != nil {
		t.Fatal(err)
	}
	due, err := st.DueOutbox(ctx, time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].Event != "message.receipt" {
		t.Fatalf("recibo deveria ser enfileirado quando habilitado: %+v", due)
	}
}

func TestNextBackoff(t *testing.T) {
	sequence := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, 135 * time.Second}
	for index, want := range sequence {
		if got := nextBackoff(index + 1); got != want {
			t.Fatalf("nextBackoff(%d) = %s, quer %s", index+1, got, want)
		}
	}
	if nextBackoff(50) > 20*time.Minute {
		t.Fatalf("backoff passou do teto: %s", nextBackoff(50))
	}
}
