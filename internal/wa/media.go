package wa

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/gif"  // decodificador de thumbnail
	_ "image/png"  // decodificador de thumbnail
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Tipos de mídia aceitos na API.
const (
	MediaImage    = "image"
	MediaVideo    = "video"
	MediaAudio    = "audio"
	MediaVoice    = "voice"
	MediaDocument = "document"
)

// MediaInput descreve uma mídia a enviar. Ou URL, ou Base64 — nunca os dois.
type MediaInput struct {
	Type     string `json:"type"`
	URL      string `json:"url,omitempty"`
	Base64   string `json:"base64,omitempty"`
	MIMEType string `json:"mimetype,omitempty"`
	Filename string `json:"filename,omitempty"`
	Caption  string `json:"caption,omitempty"`
}

// maxBase64MediaBytes limita o payload base64 aceito (a mídia em si é validada
// contra Limits.MaxMediaBytes).
const maxBase64MediaBytes = 3 << 20 // 3 MiB de base64 ≈ 2,2 MiB de arquivo

// SendMedia baixa/decodifica, sobe para o WhatsApp e envia a mensagem.
func (m *Manager) SendMedia(ctx context.Context, to string, in MediaInput) (SendResult, error) {
	if err := m.ensureReady(); err != nil {
		return SendResult{}, err
	}
	target, err := ParseTarget(to)
	if err != nil {
		return SendResult{}, invalid("%s", err.Error())
	}
	kind := strings.ToLower(strings.TrimSpace(in.Type))
	switch kind {
	case MediaImage, MediaVideo, MediaAudio, MediaVoice, MediaDocument:
	default:
		return SendResult{}, invalid("tipo de mídia inválido %q (use image|video|audio|voice|document)", in.Type)
	}

	uploadCtx, cancel := context.WithTimeout(ctx, m.options.Limits.MediaTimeout)
	defer cancel()

	data, mimeType, filename, err := m.resolveMedia(uploadCtx, kind, in)
	if err != nil {
		return SendResult{}, err
	}

	uploadType := whatsmeow.MediaDocument
	switch kind {
	case MediaImage:
		uploadType = whatsmeow.MediaImage
	case MediaVideo:
		uploadType = whatsmeow.MediaVideo
	case MediaAudio, MediaVoice:
		uploadType = whatsmeow.MediaAudio
	}
	uploaded, err := m.client.Upload(uploadCtx, data, uploadType)
	if err != nil {
		return SendResult{}, sendFailed("falha ao subir mídia: %v", err).WithCause(err)
	}

	msg := buildMediaMessage(kind, in, data, mimeType, filename, uploaded)
	return m.sendMessage(ctx, target, kind, msg)
}

// resolveMedia devolve os bytes, o mimetype e o nome do arquivo, aplicando os
// limites configurados.
func (m *Manager) resolveMedia(ctx context.Context, kind string, in MediaInput) ([]byte, string, string, error) {
	hasURL := strings.TrimSpace(in.URL) != ""
	hasBase64 := strings.TrimSpace(in.Base64) != ""
	switch {
	case hasURL && hasBase64:
		return nil, "", "", invalid("envie url ou base64, não os dois")
	case !hasURL && !hasBase64:
		return nil, "", "", invalid("informe url ou base64 da mídia")
	}

	var (
		data     []byte
		mimeType string
		filename string
		err      error
	)
	if hasURL {
		data, mimeType, filename, err = m.fetchMedia(ctx, in.URL)
	} else {
		data, err = decodeBase64Media(in.Base64)
	}
	if err != nil {
		return nil, "", "", err
	}
	if max := m.options.Limits.MaxMediaBytes; max > 0 && int64(len(data)) > max {
		return nil, "", "", &OpError{
			Kind:    KindMediaTooLarge,
			Message: fmt.Sprintf("mídia com %d bytes excede o limite de %d bytes", len(data), max),
		}
	}
	if len(data) == 0 {
		return nil, "", "", mediaUnavailable("mídia vazia")
	}

	if strings.TrimSpace(in.MIMEType) != "" {
		mimeType = strings.TrimSpace(in.MIMEType)
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = http.DetectContentType(data[:min(len(data), 512)])
	}
	mimeType = normalizeMIME(mimeType, kind)

	if strings.TrimSpace(in.Filename) != "" {
		filename = sanitizeFilename(in.Filename)
	}
	if filename == "" && hasURL {
		filename = filenameFromURL(in.URL)
	}
	if filename == "" {
		filename = defaultFilename(kind, mimeType)
	}
	return data, mimeType, filename, nil
}

// fetchMedia baixa a mídia de uma URL pública, com trava de SSRF, timeout,
// limite de bytes e sem seguir redirecionamentos.
func (m *Manager) fetchMedia(ctx context.Context, rawURL string) ([]byte, string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return nil, "", "", invalid("url de mídia inválida")
	}
	if parsed.Scheme != "https" && !(m.options.Limits.AllowHTTP && parsed.Scheme == "http") {
		return nil, "", "", invalid("url de mídia precisa ser https")
	}
	// Bloqueia destinos internos (o gateway não deve virar proxy de SSRF).
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, parsed.Hostname())
	if err != nil {
		return nil, "", "", mediaUnavailable("não foi possível resolver o host da mídia").WithCause(err)
	}
	if len(addrs) == 0 {
		return nil, "", "", mediaUnavailable("host da mídia sem endereço")
	}
	for _, addr := range addrs {
		if isBlockedIP(addr.IP) {
			return nil, "", "", invalid("url de mídia aponta para rede interna")
		}
	}

	client := &http.Client{
		Timeout: m.options.Limits.MediaTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", "", mediaUnavailable("requisição de mídia inválida").WithCause(err)
	}
	req.Header.Set("User-Agent", "woorkspace-whatsapp/1.0")
	response, err := client.Do(req)
	if err != nil {
		return nil, "", "", mediaUnavailable("falha ao baixar a mídia").WithCause(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "", "", &OpError{
			Kind:    KindMediaUnavailable,
			Message: fmt.Sprintf("servidor da mídia respondeu HTTP %d", response.StatusCode),
		}
	}

	maxBytes := m.options.Limits.MaxMediaBytes
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, "", "", mediaUnavailable("falha ao ler a mídia").WithCause(err)
	}
	if int64(len(data)) > maxBytes {
		return nil, "", "", &OpError{
			Kind:    KindMediaTooLarge,
			Message: fmt.Sprintf("mídia excede o limite de %d bytes", maxBytes),
		}
	}
	contentType := response.Header.Get("Content-Type")
	if contentType != "" {
		if mt, _, err := mime.ParseMediaType(contentType); err == nil {
			contentType = mt
		}
	}
	filename := ""
	if disposition := response.Header.Get("Content-Disposition"); disposition != "" {
		if _, params, err := mime.ParseMediaType(disposition); err == nil {
			filename = sanitizeFilename(params["filename"])
		}
	}
	return data, strings.TrimSpace(contentType), filename, nil
}

func decodeBase64Media(raw string) ([]byte, error) {
	value := strings.TrimSpace(raw)
	// Aceita data URL (data:image/png;base64,AAAA).
	if idx := strings.Index(value, "base64,"); idx >= 0 {
		value = value[idx+len("base64,"):]
	}
	value = strings.ReplaceAll(value, "\n", "")
	value = strings.ReplaceAll(value, "\r", "")
	if len(value) > maxBase64MediaBytes {
		return nil, mediaTooLarge("base64 excede o limite de 3 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		if data, stdErr := base64.RawStdEncoding.DecodeString(value); stdErr == nil {
			return data, nil
		}
		return nil, mediaUnavailable("base64 inválido").WithCause(err)
	}
	return data, nil
}

// buildMediaMessage monta o proto específico do tipo, incluindo thumbnail de
// imagem quando dá para decodificar.
func buildMediaMessage(kind string, in MediaInput, data []byte, mimeType, filename string,
	uploaded whatsmeow.UploadResponse) *waE2E.Message {
	caption := strings.TrimSpace(in.Caption)
	switch kind {
	case MediaImage:
		img := &waE2E.ImageMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			FileSHA256:    uploaded.FileSHA256,
			FileEncSHA256: uploaded.FileEncSHA256,
			FileLength:    proto.Uint64(uploaded.FileLength),
			Mimetype:      proto.String(mimeType),
		}
		if caption != "" {
			img.Caption = proto.String(caption)
		}
		if thumb, width, height, err := imageThumbnail(data); err == nil {
			img.JPEGThumbnail = thumb
			img.Width = proto.Uint32(uint32(width))
			img.Height = proto.Uint32(uint32(height))
		}
		return &waE2E.Message{ImageMessage: img}
	case MediaVideo:
		video := &waE2E.VideoMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			FileSHA256:    uploaded.FileSHA256,
			FileEncSHA256: uploaded.FileEncSHA256,
			FileLength:    proto.Uint64(uploaded.FileLength),
			Mimetype:      proto.String(mimeType),
		}
		if caption != "" {
			video.Caption = proto.String(caption)
		}
		return &waE2E.Message{VideoMessage: video}
	case MediaAudio, MediaVoice:
		audio := &waE2E.AudioMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			FileSHA256:    uploaded.FileSHA256,
			FileEncSHA256: uploaded.FileEncSHA256,
			FileLength:    proto.Uint64(uploaded.FileLength),
			Mimetype:      proto.String(mimeType),
		}
		if kind == MediaVoice {
			audio.PTT = proto.Bool(true)
		}
		return &waE2E.Message{AudioMessage: audio}
	default:
		doc := &waE2E.DocumentMessage{
			URL:           proto.String(uploaded.URL),
			DirectPath:    proto.String(uploaded.DirectPath),
			MediaKey:      uploaded.MediaKey,
			FileSHA256:    uploaded.FileSHA256,
			FileEncSHA256: uploaded.FileEncSHA256,
			FileLength:    proto.Uint64(uploaded.FileLength),
			Mimetype:      proto.String(mimeType),
			FileName:      proto.String(filename),
		}
		if caption != "" {
			doc.Caption = proto.String(caption)
		}
		return &waE2E.Message{DocumentMessage: doc}
	}
}

// imageThumbnail gera um JPEG pequeno (WhatsApp usa até ~32 KB) e devolve as
// dimensões originais. Imagens indecifráveis (HEIC, AVIF) são ignoradas.
func imageThumbnail(data []byte) ([]byte, int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, errors.New("dimensões inválidas")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, cfg.Width, cfg.Height, err
	}
	const target = 64
	ratio := float64(cfg.Width) / float64(cfg.Height)
	width, height := target, target
	if ratio > 1 {
		height = int(float64(target) / ratio)
	} else {
		width = int(float64(target) * ratio)
	}
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	thumb := image.NewRGBA(image.Rect(0, 0, width, height))
	bounds := img.Bounds()
	for y := 0; y < height; y++ {
		srcY := bounds.Min.Y + y*bounds.Dy()/height
		for x := 0; x < width; x++ {
			srcX := bounds.Min.X + x*bounds.Dx()/width
			thumb.Set(x, y, img.At(srcX, srcY))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 60}); err != nil {
		return nil, cfg.Width, cfg.Height, err
	}
	return buf.Bytes(), cfg.Width, cfg.Height, nil
}

// normalizeMIME corrige mimetypes genéricos/errados para o tipo declarado.
func normalizeMIME(mimeType, kind string) string {
	mimeType = strings.TrimSpace(strings.ToLower(mimeType))
	if i := strings.Index(mimeType, ";"); i > 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		switch kind {
		case MediaImage:
			return "image/jpeg"
		case MediaVideo:
			return "video/mp4"
		case MediaAudio, MediaVoice:
			return "audio/mpeg"
		default:
			return "application/octet-stream"
		}
	}
	switch kind {
	case MediaImage:
		if !strings.HasPrefix(mimeType, "image/") {
			return "image/jpeg"
		}
	case MediaVideo:
		if !strings.HasPrefix(mimeType, "video/") {
			return "video/mp4"
		}
	case MediaAudio, MediaVoice:
		if !strings.HasPrefix(mimeType, "audio/") {
			return "audio/mpeg"
		}
	}
	return mimeType
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(path.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "." || name == "/" || name == "" {
		return ""
	}
	if len(name) > 120 {
		name = name[:120]
	}
	return name
}

func filenameFromURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return sanitizeFilename(path.Base(parsed.Path))
}

func defaultFilename(kind, mimeType string) string {
	ext := ".bin"
	switch kind {
	case MediaImage:
		ext = ".jpg"
	case MediaVideo:
		ext = ".mp4"
	case MediaAudio, MediaVoice:
		ext = ".mp3"
	case MediaDocument:
		if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
			ext = exts[0]
		}
	}
	return "arquivo" + ext
}

// isBlockedIP recusa loopback, redes privadas, link-local e multicast.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return true
	}
	// 100.64.0.0/10 (CGNAT) e 169.254.0.0/16 já cobertos por IsPrivate/LinkLocal,
	// mas o bloco IPv6 ULA é checado explicitamente.
	if ip.To4() == nil && len(ip) == net.IPv6len && ip[0]&0xfe == 0xfc {
		return true
	}
	return false
}
