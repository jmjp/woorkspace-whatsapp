// Package webhook entrega os eventos do gateway para o woorkspace (módulo de
// webhooks de entrada) com fila durável no SQLite, assinatura HMAC-SHA256 e
// retentativa com backoff exponencial.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/store"
)

// Event é o envelope entregue ao receptor.
type Event struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	OccurredAt time.Time `json:"occurred_at"`
	Data       any       `json:"data"`
}

// Dispatcher enfileira e entrega eventos.
type Dispatcher struct {
	store   *store.Store
	url     string
	secret  string
	headers map[string]string
	allowed map[string]struct{}
	client  *http.Client
	log     *slog.Logger
	now     func() time.Time
}

// Options configura o dispatcher.
type Options struct {
	Store  *store.Store
	URL    string
	Secret string
	// Headers são enviados em toda entrega (ex.: X-Woo-Key do receptor do
	// woorkspace). Headers internos de assinatura não podem ser sobrescritos.
	Headers map[string]string
	// Events limita quais tipos são entregues automaticamente. Vazio usa só
	// "message.received": entregar "message.receipt" por padrão realimenta
	// regras que respondem mensagens (loop resposta → recibo → resposta).
	Events []string
	Log    *slog.Logger
	Client *http.Client
}

// DefaultEvents espelha o padrão do pacote config para uso direto do pacote.
var DefaultEvents = []string{"message.received"}

// New cria o dispatcher. URL/Secret vazios desligam a entrega (o gateway
// continua funcionando e apenas registra no log).
func New(opts Options) *Dispatcher {
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	events := opts.Events
	if len(events) == 0 {
		events = DefaultEvents
	}
	allowed := make(map[string]struct{}, len(events))
	for _, event := range events {
		allowed[event] = struct{}{}
	}
	return &Dispatcher{
		store:   opts.Store,
		url:     strings.TrimSpace(opts.URL),
		secret:  opts.Secret,
		headers: opts.Headers,
		allowed: allowed,
		client:  client,
		log:     log,
		now:     time.Now,
	}
}

// Enabled informa se há destino configurado.
func (d *Dispatcher) Enabled() bool { return d != nil && d.url != "" }

// Enqueue grava o evento na fila para entrega assíncrona, respeitando o filtro
// de GATEWAY_WEBHOOK_EVENTS. Quando não há destino configurado, apenas registra
// em log (sem custo de armazenamento).
func (d *Dispatcher) Enqueue(ctx context.Context, eventType string, data any) error {
	return d.enqueue(ctx, eventType, data, false)
}

// EnqueueTest enfileira um evento de teste ignorando o filtro: é um pedido
// explícito do operador, não um evento automático.
func (d *Dispatcher) EnqueueTest(ctx context.Context, data any) error {
	return d.enqueue(ctx, "webhook.test", data, true)
}

func (d *Dispatcher) enqueue(ctx context.Context, eventType string, data any, force bool) error {
	if !force {
		if _, ok := d.allowed[eventType]; !ok {
			d.log.Debug("evento fora de GATEWAY_WEBHOOK_EVENTS; não entregue",
				"event", eventType, "enabled", strings.Join(d.eventList(), ","))
			return nil
		}
	}
	event := Event{
		ID:         newDeliveryID(),
		Type:       eventType,
		OccurredAt: d.now().UTC(),
		Data:       data,
	}
	if !d.Enabled() {
		d.log.Debug("webhook desligado; evento descartado", "event", eventType, "id", event.ID)
		return nil
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("webhook: serializar evento %s: %w", eventType, err)
	}
	if err := d.store.EnqueueWebhook(ctx, eventType, payload, d.now().UTC()); err != nil {
		return err
	}
	d.log.Info("evento enfileirado para o webhook", "event", eventType, "id", event.ID, "bytes", len(payload))
	return nil
}

// eventList devolve os tipos habilitados (para log de diagnóstico).
func (d *Dispatcher) eventList() []string {
	out := make([]string, 0, len(d.allowed))
	for event := range d.allowed {
		out = append(out, event)
	}
	sort.Strings(out)
	return out
}

// Run processa a fila até o contexto ser cancelado.
func (d *Dispatcher) Run(ctx context.Context) {
	if !d.Enabled() {
		d.log.Info("webhook de saída desligado (GATEWAY_WEBHOOK_URL vazio)")
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	purge := time.NewTicker(30 * time.Minute)
	defer purge.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.drain(ctx)
		case <-purge.C:
			if removed, err := d.store.PurgeOutbox(ctx, d.now().UTC().Add(-7*24*time.Hour)); err != nil {
				d.log.Warn("falha ao limpar fila de webhooks", "err", err)
			} else if removed > 0 {
				d.log.Info("fila de webhooks limpa", "removed", removed)
			}
		}
	}
}

// drain entrega até 20 pendências por ciclo.
func (d *Dispatcher) drain(ctx context.Context) {
	items, err := d.store.DueOutbox(ctx, d.now().UTC(), 20)
	if err != nil {
		d.log.Warn("falha ao ler fila de webhooks", "err", err)
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		err := d.deliver(ctx, item)
		if err == nil {
			if markErr := d.store.MarkOutboxDelivered(ctx, item.ID); markErr != nil {
				d.log.Warn("falha ao marcar webhook entregue", "id", item.ID, "err", markErr)
			}
			d.log.Info("webhook entregue", "id", item.ID, "event", item.Event, "attempts", item.Attempts+1)
			continue
		}
		attempts := item.Attempts + 1
		backoff := nextBackoff(attempts)
		if attempts >= 8 {
			// Depois de 8 tentativas o evento fica marcado como entregue para
			// não crescer a fila para sempre; o erro fica no log e no banco.
			d.log.Error("webhook descartado após 8 tentativas", "id", item.ID, "event", item.Event, "err", err)
			_ = d.store.MarkOutboxDelivered(ctx, item.ID)
			_ = d.store.RescheduleOutbox(ctx, item.ID, attempts, d.now().UTC(), "descartado: "+err.Error())
			continue
		}
		if reschedErr := d.store.RescheduleOutbox(ctx, item.ID, attempts, d.now().UTC().Add(backoff), err.Error()); reschedErr != nil {
			d.log.Warn("falha ao reagendar webhook", "id", item.ID, "err", reschedErr)
		}
		d.log.Warn("webhook falhou; reagendado", "id", item.ID, "event", item.Event, "attempts", attempts, "in", backoff, "err", err)
	}
}

// deliver faz uma tentativa de entrega HTTP.
func (d *Dispatcher) deliver(ctx context.Context, item store.OutboxItem) error {
	timestamp := strconv.FormatInt(d.now().UTC().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(item.Payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "woorkspace-whatsapp/1.0")
	req.Header.Set("X-Woo-Event", item.Event)
	req.Header.Set("X-Woo-Delivery", deliveryID(item.Payload))
	req.Header.Set("X-Woo-Timestamp", timestamp)
	req.Header.Set("X-Woo-Signature", "sha256="+Sign(d.secret, timestamp, item.Payload))
	for name, value := range d.headers {
		req.Header.Set(name, value)
	}

	response, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("receptor respondeu HTTP %d", response.StatusCode)
}

// Sign gera a assinatura HMAC-SHA256 usada no header X-Woo-Signature. O segredo
// assina "<unix>.<corpo>", evitando replay de um corpo capturado.
func Sign(secret, timestamp string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// nextBackoff devolve 5s, 15s, 45s, 2m, 5m, 10m, 20m para tentativas 1..7.
func nextBackoff(attempt int) time.Duration {
	backoff := 5 * time.Second
	for i := 1; i < attempt && backoff < 20*time.Minute; i++ {
		backoff *= 3
	}
	if backoff > 20*time.Minute {
		backoff = 20 * time.Minute
	}
	return backoff
}

// deliveryID é o identificador de dedupe: estável para o mesmo payload, o que
// permite ao receptor reconhecer reenvios da mesma entrega.
func deliveryID(payload []byte) string {
	sum := sha256.Sum256(payload)
	return "whd_" + hex.EncodeToString(sum[:16])
}

func newDeliveryID() string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(time.Now().UnixNano(), 10)))
	return "whe_" + hex.EncodeToString(sum[:10])
}
