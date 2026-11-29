// Package wa encapsula o whatsmelow: a sessão (SQLite), o ciclo de vida da
// conexão, o pareamento por QR/código, o envio de mensagens e a tradução dos
// eventos da biblioteca para tipos estáveis usados pelo resto do gateway.
package wa

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Kind classifica um erro de operação para que a camada HTTP escolha o status
// certo e o runner do woorkspace saiba se deve tentar de novo.
type Kind string

const (
	// KindInvalidInput é entrada malformada (422).
	KindInvalidInput Kind = "invalid_input"
	// KindNotLoggedIn é sessão não pareada ainda (409).
	KindNotLoggedIn Kind = "not_logged_in"
	// KindNotConnected é sessão pareada mas offline no momento (503, retentável).
	KindNotConnected Kind = "not_connected"
	// KindRateLimited é limite local/WhatsApp atingido (429, retentável).
	KindRateLimited Kind = "rate_limited"
	// KindMediaTooLarge é mídia acima do limite (413).
	KindMediaTooLarge Kind = "media_too_large"
	// KindMediaUnavailable é falha ao baixar/decodificar a mídia (502).
	KindMediaUnavailable Kind = "media_unavailable"
	// KindUnsupported é operação não suportada para o tipo de destino (422).
	KindUnsupported Kind = "unsupported"
	// KindSendFailed é falha do envio no WhatsApp (502, retentável).
	KindSendFailed Kind = "send_failed"
)

// OpError é o erro tipado do pacote wa.
type OpError struct {
	Kind       Kind
	Message    string
	RetryAfter time.Duration
	cause      error
}

// Error implementa error.
func (e *OpError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Kind, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Message)
}

// Unwrap expõe a causa para errors.Is/As.
func (e *OpError) Unwrap() error { return e.cause }

// WithCause anexa a causa sem expô-la na serialização.
func (e *OpError) WithCause(err error) *OpError { e.cause = err; return e }

// HTTPStatus mapeia o tipo de erro para o status HTTP da API.
func (e *OpError) HTTPStatus() int {
	switch e.Kind {
	case KindInvalidInput, KindUnsupported:
		return http.StatusUnprocessableEntity
	case KindNotLoggedIn:
		return http.StatusConflict
	case KindNotConnected, KindSendFailed:
		return http.StatusServiceUnavailable
	case KindRateLimited:
		return http.StatusTooManyRequests
	case KindMediaTooLarge:
		return http.StatusRequestEntityTooLarge
	case KindMediaUnavailable:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

func invalid(format string, args ...any) *OpError {
	return &OpError{Kind: KindInvalidInput, Message: fmt.Sprintf(format, args...)}
}

func notLoggedIn() *OpError {
	return &OpError{Kind: KindNotLoggedIn, Message: "WhatsApp ainda não pareado: abra /ui e escaneie o QR."}
}

func notConnected() *OpError {
	return &OpError{Kind: KindNotConnected, Message: "sessão do WhatsApp desconectada; o gateway vai reconectar automaticamente."}
}

func sendFailed(format string, args ...any) *OpError {
	return &OpError{Kind: KindSendFailed, Message: fmt.Sprintf(format, args...)}
}

func mediaTooLarge(format string, args ...any) *OpError {
	return &OpError{Kind: KindMediaTooLarge, Message: fmt.Sprintf(format, args...)}
}

func mediaUnavailable(format string, args ...any) *OpError {
	return &OpError{Kind: KindMediaUnavailable, Message: fmt.Sprintf(format, args...)}
}

// IsKind informa se err é um OpError do tipo informado.
func IsKind(err error, kind Kind) bool {
	var opErr *OpError
	if errors.As(err, &opErr) {
		return opErr.Kind == kind
	}
	return false
}
