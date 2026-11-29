package wa

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// SendResult é o resultado de um envio aceito pelo WhatsApp.
type SendResult struct {
	ID        string    `json:"id"`
	To        string    `json:"to"`
	ChatJID   string    `json:"chat_jid"`
	Phone     string    `json:"phone,omitempty"`
	Type      string    `json:"type"`
	Status    string    `json:"status"`
	Timestamp time.Time `json:"timestamp"`
}

// LinkInput é o payload de um envio de link (texto + cartão quando possível).
type LinkInput struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Text        string `json:"text,omitempty"`
}

// CheckResult é o resultado de "esse número tem WhatsApp?".
type CheckResult struct {
	Phone        string `json:"phone"`
	JID          string `json:"jid,omitempty"`
	Exists       bool   `json:"exists"`
	VerifiedName string `json:"verified_name,omitempty"`
}

// ensureReady recusa envios quando a sessão não está utilizável.
func (m *Manager) ensureReady() error {
	if m.client == nil || m.client.Store == nil || m.client.Store.ID == nil {
		return notLoggedIn()
	}
	if !m.client.IsConnected() {
		return notConnected()
	}
	return nil
}

// sendMessage centraliza timeout, gate de conexão e tradução do SendResponse.
func (m *Manager) sendMessage(ctx context.Context, to types.JID, kind string, msg *waE2E.Message) (SendResult, error) {
	if err := m.ensureReady(); err != nil {
		return SendResult{}, err
	}
	sendCtx, cancel := context.WithTimeout(ctx, m.options.Limits.SendTimeout)
	defer cancel()

	resp, err := m.client.SendMessage(sendCtx, to, msg)
	if err != nil {
		return SendResult{}, sendFailed("falha ao enviar para %s: %v", ChatLabel(to), err).WithCause(err)
	}
	chat := resp.Chat
	if chat.IsEmpty() {
		chat = to
	}
	phone := PhoneFromJID(chat)
	if phone == "" {
		phone = PhoneFromJID(to)
	}
	return SendResult{
		ID:        string(resp.ID),
		To:        to.String(),
		ChatJID:   chat.String(),
		Phone:     phone,
		Type:      kind,
		Status:    "sent",
		Timestamp: resp.Timestamp.UTC(),
	}, nil
}

// SendText envia uma mensagem de texto simples.
func (m *Manager) SendText(ctx context.Context, to, text string) (SendResult, error) {
	target, err := ParseTarget(to)
	if err != nil {
		return SendResult{}, invalid("%s", err.Error())
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return SendResult{}, invalid("texto vazio")
	}
	if limit := m.options.Limits.MaxTextChars; limit > 0 && len([]rune(text)) > limit {
		return SendResult{}, invalid("texto com %d caracteres excede o limite de %d", len([]rune(text)), limit)
	}
	msg := &waE2E.Message{Conversation: proto.String(text)}
	return m.sendMessage(ctx, target, "text", msg)
}

// SendLink envia um link. Sem cartão rico aprovado pelo WhatsApp, o provedor
// renderiza o preview padrão; quando título/descrição vêm preenchidos eles vão
// como metadados (prévia nativa do app do destinatário).
func (m *Manager) SendLink(ctx context.Context, to string, in LinkInput) (SendResult, error) {
	target, err := ParseTarget(to)
	if err != nil {
		return SendResult{}, invalid("%s", err.Error())
	}
	link := strings.TrimSpace(in.URL)
	if link == "" {
		return SendResult{}, invalid("url obrigatória")
	}
	if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
		return SendResult{}, invalid("url deve começar com https:// ou http://")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		text = link
	}
	ext := &waE2E.ExtendedTextMessage{
		Text:        proto.String(text),
		MatchedText: proto.String(link),
	}
	if title := strings.TrimSpace(in.Title); title != "" {
		ext.Title = proto.String(title)
	}
	if description := strings.TrimSpace(in.Description); description != "" {
		ext.Description = proto.String(description)
	}
	msg := &waE2E.Message{ExtendedTextMessage: ext}
	return m.sendMessage(ctx, target, "link", msg)
}

// CheckNumbers consulta no WhatsApp quais dos telefones existem.
func (m *Manager) CheckNumbers(ctx context.Context, phones []string) ([]CheckResult, error) {
	if err := m.ensureReady(); err != nil {
		return nil, err
	}
	if len(phones) == 0 {
		return nil, invalid("informe ao menos um telefone")
	}
	if len(phones) > 20 {
		return nil, invalid("no máximo 20 telefones por consulta")
	}
	normalized := make([]string, 0, len(phones))
	originals := make(map[string]string, len(phones))
	for _, raw := range phones {
		phone, err := NormalizePhone(raw)
		if err != nil {
			return nil, invalid("%s: %v", raw, err)
		}
		normalized = append(normalized, phone)
		originals[phone] = strings.TrimSpace(raw)
	}

	checkCtx, cancel := context.WithTimeout(ctx, m.options.Limits.SendTimeout)
	defer cancel()
	responses, err := m.client.IsOnWhatsApp(checkCtx, normalized)
	if err != nil {
		return nil, sendFailed("consulta ao WhatsApp falhou: %v", err).WithCause(err)
	}
	out := make([]CheckResult, 0, len(responses))
	for _, resp := range responses {
		result := CheckResult{
			Phone:  resp.Query,
			Exists: resp.IsIn,
		}
		if !resp.JID.IsEmpty() {
			result.JID = resp.JID.String()
		}
		if resp.VerifiedName != nil {
			result.VerifiedName = resp.VerifiedName.Details.GetVerifiedName()
		}
		if original, ok := originals[resp.Query]; ok {
			result.Phone = original
		}
		out = append(out, result)
	}
	return out, nil
}

// StatusText devolve um resumo curto para logs e para o /healthz.
func (m *Manager) StatusText() string {
	snap := m.Snapshot()
	if snap.LoggedIn {
		return fmt.Sprintf("connected=%t jid=%s", snap.Connected, snap.JID)
	}
	return "not paired"
}
