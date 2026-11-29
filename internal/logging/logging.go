// Package logging configura o slog do processo com saída JSON estável, que é o
// formato que o Dokploy captura no log do container.
package logging

import (
	"io"
	"log/slog"
	"strings"
)

// New devolve um logger JSON no nível pedido. Níveis desconhecidos caem em info.
func New(level string, out io.Writer) *slog.Logger {
	var parsed slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		parsed = slog.LevelDebug
	case "warn", "warning":
		parsed = slog.LevelWarn
	case "error":
		parsed = slog.LevelError
	default:
		parsed = slog.LevelInfo
	}
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: parsed})
	return slog.New(handler)
}
