package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/wa"
)

// Códigos de erro estáveis da API (o woorkspace usa o status HTTP para decidir
// retentativa; o código serve para o humano e para o log).
const (
	CodeValidation       = "VALIDATION"
	CodeUnauthorized     = "UNAUTHORIZED"
	CodeNotFound         = "NOT_FOUND"
	CodeConflict         = "CONFLICT"
	CodeRateLimited      = "RATE_LIMITED"
	CodePayloadTooLarge  = "PAYLOAD_TOO_LARGE"
	CodeNotConnected     = "WHATSAPP_NOT_CONNECTED"
	CodeNotPaired        = "WHATSAPP_NOT_PAIRED"
	CodeUpstream         = "UPSTREAM_UNAVAILABLE"
	CodeInternal         = "INTERNAL"
	CodeMethodNotAllowed = "METHOD_NOT_ALLOWED"
)

// errorBody é o corpo de erro no formato problem+json simplificado.
type errorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
}

// errorEnvelope embrulha o erro como o resto da API do woorkspace.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

// dataEnvelope é o envelope de sucesso: o runner de integrações valida o corpo
// inteiro contra o schema `output`, por isso a forma é sempre {"data": ...}.
type dataEnvelope struct {
	Data any `json:"data"`
}

func writeData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if data == nil {
		_ = json.NewEncoder(w).Encode(dataEnvelope{Data: nil})
		return
	}
	_ = json.NewEncoder(w).Encode(dataEnvelope{Data: data})
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string, details map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{Error: errorBody{
		Code:      code,
		Message:   message,
		Details:   details,
		RequestID: requestIDFrom(r.Context()),
	}})
}

// writeWaError traduz o erro tipado do pacote wa para a resposta HTTP.
func writeWaError(w http.ResponseWriter, r *http.Request, err error) {
	var opErr *wa.OpError
	if errors.As(err, &opErr) {
		code := codeForKind(opErr.Kind)
		details := map[string]any{"kind": string(opErr.Kind)}
		if opErr.Kind == wa.KindNotConnected {
			details["retryable"] = true
		}
		if opErr.RetryAfter > 0 {
			w.Header().Set("Retry-After", retrySeconds(opErr.RetryAfter))
		}
		writeError(w, r, opErr.HTTPStatus(), code, opErr.Message, details)
		return
	}
	writeError(w, r, http.StatusInternalServerError, CodeInternal, "erro interno do gateway", nil)
}

func codeForKind(kind wa.Kind) string {
	switch kind {
	case wa.KindInvalidInput, wa.KindUnsupported:
		return CodeValidation
	case wa.KindNotLoggedIn:
		return CodeNotPaired
	case wa.KindNotConnected, wa.KindSendFailed:
		return CodeNotConnected
	case wa.KindRateLimited:
		return CodeRateLimited
	case wa.KindMediaTooLarge:
		return CodePayloadTooLarge
	case wa.KindMediaUnavailable:
		return CodeUpstream
	default:
		return CodeInternal
	}
}

func retrySeconds(wait time.Duration) string {
	seconds := int(wait.Seconds()) + 1
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

// decodeJSON lê o corpo com limite e rejeita campos desconhecidos.
func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return nil
}
