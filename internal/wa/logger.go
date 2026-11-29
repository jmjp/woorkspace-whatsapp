package wa

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// qrPNGDataURL gera o QR como PNG embutido em data URL. A UI usa isso direto,
// sem depender de biblioteca JS externa (o gateway não tem CDN).
func qrPNGDataURL(code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", fmt.Errorf("qr vazio")
	}
	png, err := qrcode.Encode(code, qrcode.Medium, 384)
	if err != nil {
		return "", fmt.Errorf("gerar PNG do QR: %w", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}

// waLogger adapta o slog do gateway para a interface do whatsmeow.
type waLogger struct {
	log    *slog.Logger
	module string
}

func newWALogger(log *slog.Logger, module string) waLog.Logger {
	if log == nil {
		log = slog.Default()
	}
	return &waLogger{log: log, module: module}
}

// logf formata a mensagem no estilo printf da biblioteca e a entrega ao slog.
func (l *waLogger) logf(level slog.Level, msg string, args ...any) {
	text := fmt.Sprintf(msg, args...)
	l.log.Log(context.Background(), level, text, "module", l.module)
}

func (l *waLogger) Debugf(msg string, args ...any) { l.logf(slog.LevelDebug, msg, args...) }
func (l *waLogger) Infof(msg string, args ...any)  { l.logf(slog.LevelInfo, msg, args...) }
func (l *waLogger) Warnf(msg string, args ...any)  { l.logf(slog.LevelWarn, msg, args...) }
func (l *waLogger) Errorf(msg string, args ...any) { l.logf(slog.LevelError, msg, args...) }
func (l *waLogger) Sub(module string) waLog.Logger {
	return &waLogger{log: l.log, module: l.module + "/" + module}
}
