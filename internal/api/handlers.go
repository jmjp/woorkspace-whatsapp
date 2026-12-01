package api

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/store"
	"github.com/jmjp/woorkspace-whatsapp/internal/wa"
)

// healthz é o liveness probe: só responde 200 se o processo está vivo.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeData(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
	})
}

// readyz é o readiness probe: banco acessível é o mínimo para atender.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeData(w, http.StatusServiceUnavailable, map[string]any{
			"status": "degraded",
			"error":  "banco indisponível",
		})
		return
	}
	snapshot := s.wa.Snapshot()
	writeData(w, http.StatusOK, map[string]any{
		"status":   "ready",
		"whatsapp": snapshot.State,
		"version":  s.version,
	})
}

// status devolve o estado da sessão e contadores.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	counts, err := s.store.Counts(ctx)
	if err != nil {
		s.log.Warn("falha ao contar mensagens", "err", err)
		counts = map[string]int64{}
	}
	snapshot := s.wa.Snapshot()
	writeData(w, http.StatusOK, map[string]any{
		"gateway": map[string]any{
			"version":          s.version,
			"uptime_seconds":   int64(time.Since(s.startedAt).Seconds()),
			"webhook_enabled":  s.webhook != nil && s.webhook.Enabled(),
			"webhook_events":   s.cfg.WebhookEvents,
			"api_rate_per_min": s.cfg.RatePerMinute,
			"max_media_bytes":  s.cfg.MaxMediaBytes,
		},
		"whatsapp": snapshot,
		"counters": counts,
	})
}

// pairingStatus devolve o snapshot (inclui o QR vigente, quando houver).
func (s *Server) pairingStatus(w http.ResponseWriter, r *http.Request) {
	writeData(w, http.StatusOK, s.wa.Snapshot())
}

// startPairing (re)liga o fluxo de QR.
func (s *Server) startPairing(w http.ResponseWriter, r *http.Request) {
	if err := s.wa.BeginPairing(); err != nil {
		writeWaError(w, r, err)
		return
	}
	writeData(w, http.StatusAccepted, s.wa.Snapshot())
}

// pairByPhone inicia o pareamento por código de 8 dígitos.
func (s *Server) pairByPhone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSON(w, r, 1<<10, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "corpo inválido: "+err.Error(), nil)
		return
	}
	code, err := s.wa.PairPhone(r.Context(), body.Phone)
	if err != nil {
		writeWaError(w, r, err)
		return
	}
	writeData(w, http.StatusOK, map[string]any{
		"phone":   body.Phone,
		"code":    code,
		"expires": "o código expira em poucos minutos",
		"how_to":  "No celular: WhatsApp > Dispositivos conectados > Conectar com número de telefone",
		"warning": "o código substitui o QR; escaneie ou use o código, não os dois",
	})
}

// logout encerra a sessão e volta ao estado de pareamento.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if err := s.wa.Logout(r.Context()); err != nil {
		writeWaError(w, r, err)
		return
	}
	writeData(w, http.StatusAccepted, map[string]any{"logged_out": true})
}

type textRequest struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

// sendText envia uma mensagem de texto.
func (s *Server) sendText(w http.ResponseWriter, r *http.Request) {
	var body textRequest
	if err := decodeJSON(w, r, 64<<10, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "corpo inválido: "+err.Error(), nil)
		return
	}
	result, err := s.wa.SendText(r.Context(), body.To, body.Text)
	if err != nil {
		writeWaError(w, r, err)
		return
	}
	s.recordOutbound(r.Context(), result, body.Text, "", "", 0)
	writeData(w, http.StatusOK, result)
}

// sendLink envia um link com metadados opcionais de prévia.
func (s *Server) sendLink(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To          string `json:"to"`
		URL         string `json:"url"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Text        string `json:"text"`
	}
	if err := decodeJSON(w, r, 64<<10, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "corpo inválido: "+err.Error(), nil)
		return
	}
	input := wa.LinkInput{URL: body.URL, Title: body.Title, Description: body.Description, Text: body.Text}
	result, err := s.wa.SendLink(r.Context(), body.To, input)
	if err != nil {
		writeWaError(w, r, err)
		return
	}
	text := body.Text
	if strings.TrimSpace(text) == "" {
		text = body.URL
	}
	s.recordOutbound(r.Context(), result, text, "", "", 0)
	writeData(w, http.StatusOK, result)
}

// sendMedia envia imagem, vídeo, áudio ou documento.
func (s *Server) sendMedia(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To          string `json:"to"`
		Type        string `json:"type"`
		URL         string `json:"url"`
		ArtifactURL string `json:"artifact_url"`
		Base64      string `json:"base64"`
		Content     string `json:"content"`
		MIMEType    string `json:"mimetype"`
		Filename    string `json:"filename"`
		Caption     string `json:"caption"`
	}
	// 4 MiB cobre base64 de até ~3 MiB mais o JSON.
	if err := decodeJSON(w, r, 4<<20, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "corpo inválido: "+err.Error(), nil)
		return
	}
	if strings.TrimSpace(body.Type) == "" {
		// Default do contrato: conteúdo/arquivo é documento.
		body.Type = "document"
	}
	// `artifact_url` é o campo que a ação deliver_artifact do woorkspace injeta
	// por padrão; ele é um alias de `url` para o mesmo download de mídia.
	urlValue := strings.TrimSpace(body.URL)
	if urlValue == "" {
		urlValue = strings.TrimSpace(body.ArtifactURL)
	}
	base64Value := strings.TrimSpace(body.Base64)
	// `content` é conteúdo inline (texto/HTML) enviado como arquivo pequeno,
	// útil para automações que geram resumo/relatório e anexam como documento.
	if urlValue == "" && base64Value == "" && strings.TrimSpace(body.Content) != "" {
		if len(body.Content) > 2<<20 {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
				"content excede o limite de 2 MiB; use url para arquivos maiores", nil)
			return
		}
		base64Value = base64.StdEncoding.EncodeToString([]byte(body.Content))
	}
	input := wa.MediaInput{
		Type: body.Type, URL: urlValue, Base64: base64Value,
		MIMEType: body.MIMEType, Filename: body.Filename, Caption: body.Caption,
	}
	result, err := s.wa.SendMedia(r.Context(), body.To, input)
	if err != nil {
		writeWaError(w, r, err)
		return
	}
	s.recordOutbound(r.Context(), result, body.Caption, body.MIMEType, body.Filename, 0)
	writeData(w, http.StatusOK, result)
}

// sendBulk envia vários textos em sequência, devolvendo o resultado item a item.
// Ideal para cobranças/lembretes em lote: falha de um destinatário não derruba o
// resto, e o woorkspace vê exatamente o que passou.
func (s *Server) sendBulk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []textRequest `json:"messages"`
		Interval int           `json:"interval_ms"`
	}
	if err := decodeJSON(w, r, 256<<10, &body); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "corpo inválido: "+err.Error(), nil)
		return
	}
	if len(body.Messages) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "informe ao menos uma mensagem", nil)
		return
	}
	if len(body.Messages) > s.cfg.MaxBulkItems {
		writeError(w, r, http.StatusBadRequest, CodeValidation,
			"no máximo "+strconv.Itoa(s.cfg.MaxBulkItems)+" mensagens por lote", nil)
		return
	}
	interval := time.Duration(body.Interval) * time.Millisecond
	if interval <= 0 {
		interval = 300 * time.Millisecond
	}
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}

	type itemResult struct {
		To   string `json:"to"`
		OK   bool   `json:"ok"`
		ID   string `json:"id,omitempty"`
		Err  string `json:"error,omitempty"`
		Code string `json:"code,omitempty"`
	}
	results := make([]itemResult, 0, len(body.Messages))
	sent := 0
	for index, message := range body.Messages {
		if index > 0 {
			select {
			case <-r.Context().Done():
				writeError(w, r, http.StatusRequestTimeout, CodeUpstream, "lote cancelado pelo cliente", nil)
				return
			case <-time.After(interval):
			}
		}
		result, err := s.wa.SendText(r.Context(), message.To, message.Text)
		if err != nil {
			item := itemResult{To: message.To, OK: false, Err: err.Error()}
			if opErr, ok := err.(*wa.OpError); ok {
				item.Code = string(opErr.Kind)
				item.Err = opErr.Message
			}
			results = append(results, item)
			continue
		}
		s.recordOutbound(r.Context(), result, message.Text, "", "", 0)
		results = append(results, itemResult{To: message.To, OK: true, ID: result.ID})
		sent++
	}
	writeData(w, http.StatusOK, map[string]any{
		"sent":    sent,
		"failed":  len(results) - sent,
		"results": results,
	})
}

// messageDetail devolve uma mensagem e o histórico de recibos.
func (s *Server) messageDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "id obrigatório", nil)
		return
	}
	message, receipts, err := s.store.Message(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "mensagem não encontrada", nil)
		return
	}
	if err != nil {
		s.log.Error("falha ao carregar mensagem", "id", id, "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "erro ao carregar mensagem", nil)
		return
	}
	writeData(w, http.StatusOK, map[string]any{
		"message":  message,
		"receipts": receipts,
	})
}

// checkNumbers responde se os telefones têm WhatsApp.
func (s *Server) checkNumbers(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query()["phones"]
	if len(raw) == 0 {
		raw = r.URL.Query()["phone"]
	}
	var phones []string
	for _, value := range raw {
		for _, part := range strings.Split(value, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				phones = append(phones, trimmed)
			}
		}
	}
	results, err := s.wa.CheckNumbers(r.Context(), phones)
	if err != nil {
		writeWaError(w, r, err)
		return
	}
	writeData(w, http.StatusOK, map[string]any{"results": results})
}

// inbox devolve mensagens recebidas (polling), com filtro por timestamp.
func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	var since time.Time
	if raw := r.URL.Query().Get("since"); raw != "" {
		parsed, err := parseTime(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation,
				"since deve ser RFC3339 ou timestamp unix (s/ms)", nil)
			return
		}
		since = parsed
	}
	messages, err := s.store.Inbound(r.Context(), since, limit)
	if err != nil {
		s.log.Error("falha ao listar inbox", "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "erro ao listar inbox", nil)
		return
	}
	if messages == nil {
		messages = []store.Message{}
	}
	next := time.Time{}
	if len(messages) > 0 {
		next = messages[len(messages)-1].WATimestamp
	}
	writeData(w, http.StatusOK, map[string]any{
		"messages":   messages,
		"count":      len(messages),
		"since":      since,
		"next_since": next,
	})
}

// webhookTest enfileira um evento de teste para validar a integração com o
// receptor de webhooks do woorkspace.
func (s *Server) webhookTest(w http.ResponseWriter, r *http.Request) {
	if s.webhook == nil || !s.webhook.Enabled() {
		writeError(w, r, http.StatusConflict, CodeConflict,
			"webhook de saída desligado: defina GATEWAY_WEBHOOK_URL no ambiente", nil)
		return
	}
	if err := s.webhook.EnqueueTest(r.Context(), map[string]any{
		"message": "evento de teste do woorkspace-whatsapp",
		"sent_at": time.Now().UTC(),
	}); err != nil {
		s.log.Error("falha ao enfileirar webhook de teste", "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "erro ao enfileirar webhook", nil)
		return
	}
	writeData(w, http.StatusAccepted, map[string]any{"enqueued": true})
}

// serveOpenAPI entrega o documento OpenAPI embutido.
func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(s.openapi)
}

// serveUI entrega a página de pareamento/testes.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(s.ui)
}

// recordOutbound grava a mensagem enviada no histórico local.
func (s *Server) recordOutbound(ctx context.Context, result wa.SendResult, text, mime, filename string, size int64) {
	message := store.Message{
		ID:            result.ID,
		Direction:     store.DirectionOut,
		ChatJID:       result.ChatJID,
		ChatPhone:     result.Phone,
		Type:          result.Type,
		Text:          text,
		MediaMIMEType: mime,
		MediaFilename: filename,
		MediaSize:     size,
		Status:        store.StatusSent,
		WATimestamp:   result.Timestamp,
		CreatedAt:     time.Now().UTC(),
	}
	if err := s.store.SaveMessage(ctx, message); err != nil {
		s.log.Warn("falha ao gravar mensagem enviada", "id", result.ID, "err", err)
	}
}

// parseTime aceita RFC3339 ou unix em segundos/milissegundos.
func parseTime(raw string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.UTC(), nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	if value > 1e12 {
		return time.UnixMilli(value).UTC(), nil
	}
	return time.Unix(value, 0).UTC(), nil
}
