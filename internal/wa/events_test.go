package wa

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestDescribeMessageText(t *testing.T) {
	described, err := describeMessage(&waE2E.Message{Conversation: proto.String("  oi  ")})
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if described.Type != "text" || described.Text != "oi" {
		t.Fatalf("descrição inesperada: %+v", described)
	}
}

func TestDescribeMessageExtendedTextWithReply(t *testing.T) {
	msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String("resposta"),
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("origem-1")},
	}}
	described, err := describeMessage(msg)
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if described.Text != "resposta" || described.ReplyToID != "origem-1" {
		t.Fatalf("descrição inesperada: %+v", described)
	}
}

func TestDescribeMessageImage(t *testing.T) {
	msg := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption:    proto.String("comprovante"),
		Mimetype:   proto.String("image/jpeg"),
		FileLength: proto.Uint64(2048),
	}}
	described, err := describeMessage(msg)
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if described.Type != "image" || described.Text != "comprovante" || described.Size != 2048 {
		t.Fatalf("descrição inesperada: %+v", described)
	}
}

func TestDescribeMessageUnwrapsEphemeral(t *testing.T) {
	inner := &waE2E.Message{Conversation: proto.String("sumindo")}
	wrapped := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: inner}}
	described, err := describeMessage(wrapped)
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if described.Text != "sumindo" {
		t.Fatalf("esperava desembrulhar efêmera: %+v", described)
	}
}

func TestDescribeMessageUnsupported(t *testing.T) {
	if _, err := describeMessage(&waE2E.Message{}); err == nil {
		t.Fatal("esperava erro para mensagem vazia")
	}
}

func TestNormalizeMIME(t *testing.T) {
	cases := map[string]string{
		"":                         "image/jpeg",
		"application/octet-stream": "image/jpeg",
		"text/plain":               "image/jpeg",
		"image/png":                "image/png",
		"image/png; charset=utf-8": "image/png",
	}
	for input, want := range cases {
		if got := normalizeMIME(input, MediaImage); got != want {
			t.Fatalf("normalizeMIME(%q) = %q, quer %q", input, got, want)
		}
	}
	if got := normalizeMIME("", MediaDocument); got != "application/octet-stream" {
		t.Fatalf("documento padrão: %q", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		`..\\etc\\passwd`:    "passwd",
		"/tmp/relatorio.pdf": "relatorio.pdf",
		"":                   "",
		".":                  "",
	}
	for input, want := range cases {
		if got := sanitizeFilename(input); got != want {
			t.Fatalf("sanitizeFilename(%q) = %q, quer %q", input, got, want)
		}
	}
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "172.16.0.1", "169.254.1.1", "::1", "fc00::1", "0.0.0.0"}
	for _, raw := range blocked {
		if !isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("%s deveria ser bloqueado", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if isBlockedIP(net.ParseIP(raw)) {
			t.Fatalf("%s deveria ser permitido", raw)
		}
	}
	if !isBlockedIP(nil) {
		t.Fatal("IP nil deveria ser bloqueado")
	}
}

func TestImageThumbnail(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 120, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 120; x++ {
			source.Set(x, y, color.RGBA{R: 200, G: 40, B: 40, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatal(err)
	}
	thumbnail, width, height, err := imageThumbnail(buffer.Bytes())
	if err != nil {
		t.Fatalf("thumbnail: %v", err)
	}
	if width != 120 || height != 60 {
		t.Fatalf("dimensões inesperadas: %dx%d", width, height)
	}
	if len(thumbnail) == 0 {
		t.Fatal("thumbnail vazio")
	}
	if _, _, err := image.Decode(bytes.NewReader(thumbnail)); err != nil {
		t.Fatalf("thumbnail não é imagem válida: %v", err)
	}
}

func TestQRPNGDataURL(t *testing.T) {
	dataURL, err := qrPNGDataURL("2@abc,def,ghi,jkl")
	if err != nil {
		t.Fatalf("qr: %v", err)
	}
	if len(dataURL) < 100 || dataURL[:22] != "data:image/png;base64," {
		t.Fatalf("data URL inesperada: %q", dataURL[:min(len(dataURL), 40)])
	}
	if _, err := qrPNGDataURL("   "); err == nil {
		t.Fatal("esperava erro para QR vazio")
	}
}
