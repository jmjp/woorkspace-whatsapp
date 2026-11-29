package wa

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	_ "modernc.org/sqlite" // driver SQLite puro Go (sem CGO)
)

// State resume o ciclo de vida da sessão para a API e para a UI.
type State string

const (
	StateStarting     State = "starting"
	StatePairing      State = "pairing"
	StateConnected    State = "connected"
	StateDisconnected State = "disconnected"
	StateLoggedOut    State = "logged_out"
)

// QRCode é o último QR de pareamento gerado.
type QRCode struct {
	Code       string    `json:"code"`
	PNGDataURL string    `json:"png_data_url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Snapshot é a visão pública da conexão (nunca inclui credenciais).
type Snapshot struct {
	State         State      `json:"state"`
	Connected     bool       `json:"connected"`
	LoggedIn      bool       `json:"logged_in"`
	JID           string     `json:"jid,omitempty"`
	Phone         string     `json:"phone,omitempty"`
	PushName      string     `json:"push_name,omitempty"`
	Platform      string     `json:"platform,omitempty"`
	ConnectedAt   *time.Time `json:"connected_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
	UptimeSeconds int64      `json:"uptime_seconds"`
	QR            *QRCode    `json:"qr,omitempty"`
}

// Hooks recebe os eventos já normalizados. Qualquer hook nil é ignorado.
type Hooks struct {
	OnInbound func(ctx context.Context, msg Inbound)
	OnReceipt func(ctx context.Context, receipt ReceiptEvent)
	OnState   func(ctx context.Context, snap Snapshot)
}

// Inbound é uma mensagem recebida (já traduzida da biblioteca).
type Inbound struct {
	ID            string    `json:"id"`
	ChatJID       string    `json:"chat_jid"`
	ChatPhone     string    `json:"chat_phone,omitempty"`
	SenderJID     string    `json:"sender_jid,omitempty"`
	SenderPhone   string    `json:"sender_phone,omitempty"`
	SenderName    string    `json:"sender_name,omitempty"`
	IsGroup       bool      `json:"is_group"`
	Type          string    `json:"type"`
	Text          string    `json:"text,omitempty"`
	MediaMIMEType string    `json:"media_mime,omitempty"`
	MediaFilename string    `json:"media_filename,omitempty"`
	MediaSize     int64     `json:"media_size,omitempty"`
	ReplyToID     string    `json:"reply_to_id,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
}

// ReceiptEvent é um recibo de entrega/leitura de uma mensagem nossa.
type ReceiptEvent struct {
	MessageIDs  []string  `json:"message_ids"`
	Type        string    `json:"type"`
	ChatJID     string    `json:"chat_jid,omitempty"`
	Participant string    `json:"participant,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

// Limits são os tetos de recurso aplicados pelo gerenciador.
type Limits struct {
	MaxMediaBytes int64
	MaxTextChars  int
	MediaTimeout  time.Duration
	SendTimeout   time.Duration
	AllowHTTP     bool
}

// Options configura o gerenciador.
type Options struct {
	// DBPath é o arquivo SQLite da sessão do whatsmeow.
	DBPath string
	Log    *slog.Logger
	// AutoPair inicia o pareamento por QR assim que o gateway sobe.
	AutoPair bool
	Hooks    Hooks
	Limits   Limits
}

// Manager é o dono do client whatsmeow e do estado da sessão.
type Manager struct {
	log     *slog.Logger
	options Options

	container *sqlstore.Container
	client    *whatsmeow.Client

	startedAt time.Time
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup

	mu          sync.RWMutex
	state       State
	qr          *QRCode
	lastError   string
	connectedAt *time.Time
	pairing     bool
	cancelPair  context.CancelFunc
}

// New abre a sessão persistida, cria o client e registra o handler de eventos.
func New(ctx context.Context, opts Options) (*Manager, error) {
	if strings.TrimSpace(opts.DBPath) == "" {
		return nil, errors.New("wa: DBPath obrigatório")
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.Limits.MaxMediaBytes <= 0 {
		opts.Limits.MaxMediaBytes = 16 << 20
	}
	if opts.Limits.MediaTimeout <= 0 {
		opts.Limits.MediaTimeout = 45 * time.Second
	}
	if opts.Limits.SendTimeout <= 0 {
		opts.Limits.SendTimeout = 20 * time.Second
	}

	waLogger := newWALogger(opts.Log, "whatsmeow")
	dsn := "file:" + filepath.ToSlash(opts.DBPath) +
		"?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"

	container, err := sqlstore.New(ctx, "sqlite", dsn, waLogger.Sub("Store"))
	if err != nil {
		return nil, fmt.Errorf("wa: abrir sessão em %s: %w", opts.DBPath, err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		_ = container.Close()
		return nil, fmt.Errorf("wa: carregar dispositivo: %w", err)
	}

	client := whatsmeow.NewClient(device, waLogger)
	client.EnableAutoReconnect = true

	manager := &Manager{
		log:       opts.Log,
		options:   opts,
		container: container,
		client:    client,
		state:     StateStarting,
	}
	client.AddEventHandler(manager.handleEvent)
	return manager, nil
}

// Client expõe o client para operações específicas (usado só dentro do pacote,
// mantido aqui para testes e para o envio de mídia).
func (m *Manager) Client() *whatsmeow.Client { return m.client }

// Start inicia a conexão (ou o pareamento) e a supervisão da sessão.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.ctx != nil {
		m.mu.Unlock()
		return
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.startedAt = time.Now()
	m.mu.Unlock()

	if m.client.Store.ID == nil {
		m.setState(StatePairing)
		if m.options.AutoPair {
			if err := m.BeginPairing(); err != nil {
				m.log.Warn("não foi possível iniciar o pareamento", "err", err)
			}
		}
		return
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.connectLoop(m.ctx)
	}()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.watchdog(m.ctx)
	}()
}

// Close encerra o client e fecha o banco da sessão.
func (m *Manager) Close() {
	m.mu.Lock()
	cancel := m.cancel
	cancelPair := m.cancelPair
	m.mu.Unlock()
	if cancelPair != nil {
		cancelPair()
	}
	if cancel != nil {
		cancel()
	}
	m.client.Disconnect()
	m.wg.Wait()
	if m.container != nil {
		_ = m.container.Close()
	}
}

// Snapshot devolve o estado atual da sessão.
func (m *Manager) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() Snapshot {
	snap := Snapshot{
		State:       m.state,
		LoggedIn:    m.client != nil && m.client.Store != nil && m.client.Store.ID != nil,
		LastError:   m.lastError,
		UpdatedAt:   time.Now().UTC(),
		ConnectedAt: m.connectedAt,
	}
	if !m.startedAt.IsZero() {
		snap.UptimeSeconds = int64(time.Since(m.startedAt).Seconds())
	}
	if m.client != nil {
		snap.Connected = m.client.IsConnected()
		if m.client.Store != nil {
			if m.client.Store.ID != nil {
				snap.JID = m.client.Store.ID.String()
				snap.Phone = PhoneFromJID(*m.client.Store.ID)
			}
			snap.PushName = m.client.Store.PushName
			snap.Platform = m.client.Store.Platform
		}
	}
	if m.qr != nil && time.Now().Before(m.qr.ExpiresAt) && (snap.State == StatePairing || !snap.LoggedIn) {
		q := *m.qr
		snap.QR = &q
	}
	return snap
}

// BeginPairing garante o fluxo de QR ligado. É erro chamar com sessão ativa.
func (m *Manager) BeginPairing() error {
	if m.client.Store.ID != nil {
		return invalid("sessão já pareada; faça logout para parear outro número")
	}
	m.mu.Lock()
	if m.pairing {
		m.mu.Unlock()
		return nil
	}
	if m.ctx == nil {
		m.mu.Unlock()
		return invalid("gateway ainda inicializando; tente de novo em instantes")
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.pairing = true
	m.cancelPair = cancel
	m.qr = nil
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			m.pairing = false
			m.cancelPair = nil
			m.mu.Unlock()
			cancel()
		}()
		for {
			if ctx.Err() != nil || m.client.Store.ID != nil {
				return
			}
			err := m.runPairingCycle(ctx)
			if err != nil && ctx.Err() == nil {
				m.setError("pareamento: " + err.Error())
				m.setState(StatePairing)
				select {
				case <-ctx.Done():
					return
				case <-time.After(4 * time.Second):
				}
				continue
			}
			if m.client.Store.ID != nil || ctx.Err() != nil {
				return
			}
		}
	}()
	return nil
}

// PairPhone inicia o pareamento por código de 8 dígitos (para quem não consegue
// escanear o QR). Devolve o código que deve ser digitado no WhatsApp do celular.
func (m *Manager) PairPhone(ctx context.Context, phone string) (string, error) {
	if m.client.Store.ID != nil {
		return "", invalid("sessão já pareada; faça logout para parear outro número")
	}
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return "", invalid("%s", err.Error())
	}
	// O pareamento por código não pode coexistir com o canal de QR.
	m.mu.Lock()
	if m.cancelPair != nil {
		m.cancelPair()
	}
	m.pairing = false
	m.cancelPair = nil
	m.mu.Unlock()
	time.Sleep(500 * time.Millisecond)

	code, err := m.client.PairPhone(ctx, normalized, true, whatsmeow.PairClientChrome, "woorkspace-whatsapp")
	if err != nil {
		return "", sendFailed("falha ao gerar código de pareamento: %v", err).WithCause(err)
	}
	m.setState(StatePairing)
	return code, nil
}

// Logout encerra a sessão no WhatsApp e permite parear outro número.
func (m *Manager) Logout(ctx context.Context) error {
	if m.client.Store.ID == nil {
		return invalid("não há sessão pareada para desconectar")
	}
	if err := m.client.Logout(ctx); err != nil {
		return sendFailed("falha ao desconectar: %v", err).WithCause(err)
	}
	m.client.Disconnect()
	m.setState(StateLoggedOut)
	m.mu.Lock()
	m.connectedAt = nil
	m.qr = nil
	m.mu.Unlock()
	if m.options.AutoPair {
		go func() {
			time.Sleep(2 * time.Second)
			_ = m.BeginPairing()
		}()
	}
	return nil
}

func (m *Manager) connectLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if m.client.IsConnected() {
			return
		}
		err := m.client.Connect()
		if err == nil {
			return
		}
		m.setError("conexão: " + err.Error())
		m.setState(StateDisconnected)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// watchdog reconecta quando a biblioteca para de tentar (ex.: rede caiu muito
// tempo) e mantém o snapshot coerente.
func (m *Manager) watchdog(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if m.client.Store.ID == nil {
			continue
		}
		m.mu.RLock()
		state := m.state
		m.mu.RUnlock()
		if state == StateLoggedOut || state == StatePairing {
			continue
		}
		if !m.client.IsConnected() {
			m.log.Info("WhatsApp desconectado; tentando reconectar")
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				m.connectLoop(ctx)
			}()
		}
	}
}

// runPairingCycle consome um canal de QR até o pareamento concluir, o código
// expirar ou o contexto ser cancelado.
func (m *Manager) runPairingCycle(ctx context.Context) error {
	qrChan, err := m.client.GetQRChannel(ctx)
	if err != nil {
		return fmt.Errorf("abrir canal de QR: %w", err)
	}
	if err := m.client.Connect(); err != nil {
		return fmt.Errorf("conectar: %w", err)
	}
	m.setState(StatePairing)
	for {
		select {
		case <-ctx.Done():
			m.client.Disconnect()
			return nil
		case item, ok := <-qrChan:
			if !ok {
				return nil
			}
			switch item.Event {
			case whatsmeow.QRChannelEventCode:
				m.setQR(item.Code, item.Timeout)
			case whatsmeow.QRChannelEventError:
				return fmt.Errorf("erro de pareamento: %w", item.Error)
			case whatsmeow.QRChannelEventPasskeyRequest, whatsmeow.QRChannelEventPasskeyResponse:
				m.log.Info("pareamento com passkey não suportado; use o QR padrão")
			default:
				if item.Event == whatsmeow.QRChannelSuccess.Event {
					m.log.Info("pareamento concluído")
					m.mu.Lock()
					m.qr = nil
					m.lastError = ""
					m.mu.Unlock()
					return nil
				}
			}
		}
	}
}

func (m *Manager) setQR(code string, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	dataURL, err := qrPNGDataURL(code)
	if err != nil {
		m.log.Warn("falha ao gerar PNG do QR", "err", err)
	}
	m.mu.Lock()
	m.qr = &QRCode{
		Code:       code,
		PNGDataURL: dataURL,
		ExpiresAt:  time.Now().UTC().Add(timeout),
	}
	m.mu.Unlock()
}

func (m *Manager) setState(state State) {
	m.mu.Lock()
	changed := m.state != state
	m.state = state
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if changed {
		m.log.Info("estado do WhatsApp", "state", state)
	}
	m.emitState(snap)
}

func (m *Manager) setError(message string) {
	m.mu.Lock()
	m.lastError = message
	m.mu.Unlock()
	if message != "" {
		m.log.Warn("erro de WhatsApp", "err", message)
	}
}

func (m *Manager) emitState(snap Snapshot) {
	if m.options.Hooks.OnState == nil {
		return
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	m.options.Hooks.OnState(ctx, snap)
}

func (m *Manager) emitInbound(msg Inbound) {
	if m.options.Hooks.OnInbound == nil {
		return
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	m.options.Hooks.OnInbound(ctx, msg)
}

func (m *Manager) emitReceipt(receipt ReceiptEvent) {
	if m.options.Hooks.OnReceipt == nil {
		return
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	m.options.Hooks.OnReceipt(ctx, receipt)
}

// handleEvent traduz os eventos da biblioteca. Roda na goroutine do whatsmeow,
// então nunca bloqueia: os hooks devem ser rápidos ou enfileirar.
func (m *Manager) handleEvent(evt any) {
	switch v := evt.(type) {
	case *events.Connected:
		now := time.Now().UTC()
		m.mu.Lock()
		m.state = StateConnected
		m.lastError = ""
		m.connectedAt = &now
		m.qr = nil
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.log.Info("WhatsApp conectado", "jid", snap.JID, "push_name", snap.PushName)
		m.emitState(snap)
	case *events.Disconnected:
		m.mu.Lock()
		if m.state != StateLoggedOut && m.state != StatePairing {
			m.state = StateDisconnected
		}
		m.connectedAt = nil
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.emitState(snap)
	case *events.StreamReplaced:
		m.setError("outra instância conectou com a mesma sessão (stream substituído)")
		m.setState(StateDisconnected)
	case *events.PairSuccess:
		m.mu.Lock()
		m.lastError = ""
		m.mu.Unlock()
		m.log.Info("dispositivo pareado", "jid", v.ID.String(), "platform", v.Platform)
	case *events.PairError:
		m.setError("pareamento rejeitado: " + v.Error.Error())
	case *events.LoggedOut:
		m.mu.Lock()
		m.state = StateLoggedOut
		m.connectedAt = nil
		m.qr = nil
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.emitState(snap)
		m.log.Warn("sessão encerrada no celular (logout)")
	case *events.ConnectFailure:
		m.setError("falha de conexão: " + v.Message)
		m.setState(StateDisconnected)
	case *events.TemporaryBan:
		m.setError(fmt.Sprintf("número temporariamente banido pelo WhatsApp (%s)", v.Code.String()))
	case *events.Message:
		m.handleIncomingMessage(v)
	case *events.UndecryptableMessage:
		m.log.Warn("mensagem não decifrável", "chat", v.Info.Chat.String(), "reason", string(v.DecryptFailMode))
	case *events.Receipt:
		m.handleReceipt(v)
	}
}

func (m *Manager) handleReceipt(v *events.Receipt) {
	var kind string
	switch v.Type {
	case types.ReceiptTypeDelivered:
		kind = "delivered"
	case types.ReceiptTypeRead, types.ReceiptTypeReadSelf:
		kind = "read"
	case types.ReceiptTypePlayed, types.ReceiptTypePlayedSelf:
		kind = "played"
	default:
		return
	}
	ids := make([]string, 0, len(v.MessageIDs))
	for _, id := range v.MessageIDs {
		ids = append(ids, string(id))
	}
	if len(ids) == 0 {
		return
	}
	m.emitReceipt(ReceiptEvent{
		MessageIDs:  ids,
		Type:        kind,
		ChatJID:     v.Chat.String(),
		Participant: v.Sender.String(),
		Timestamp:   v.Timestamp.UTC(),
	})
}

// handleIncomingMessage converte o proto do WhatsApp em Inbound.
func (m *Manager) handleIncomingMessage(v *events.Message) {
	info := v.Info
	if info.IsFromMe {
		return
	}
	if info.Chat.Server == types.BroadcastServer {
		return
	}
	if m.isOwnEcho(info) {
		// Cópia da própria conta (self-chat ou mensagem espelhada de outro
		// dispositivo): nunca é entrada de terceiro e não deve virar gatilho.
		m.log.Debug("mensagem espelhada da própria conta ignorada", "id", info.ID, "chat", info.Chat.String())
		return
	}
	msg := Inbound{
		ID:          string(info.ID),
		ChatJID:     info.Chat.String(),
		ChatPhone:   BestEffortPhone(info.Chat, info.RecipientAlt),
		SenderJID:   info.Sender.String(),
		SenderPhone: BestEffortPhone(info.Sender, info.SenderAlt),
		SenderName:  info.PushName,
		IsGroup:     info.IsGroup,
		Timestamp:   info.Timestamp.UTC(),
	}
	content, err := describeMessage(v.Message)
	if err != nil {
		m.log.Debug("mensagem sem conteúdo suportado", "id", msg.ID, "err", err)
		msg.Type = "unsupported"
	} else {
		msg.Type = content.Type
		msg.Text = content.Text
		msg.MediaMIMEType = content.MIMEType
		msg.MediaFilename = content.Filename
		msg.MediaSize = content.Size
		msg.ReplyToID = content.ReplyToID
	}
	m.log.Info("mensagem recebida", "id", msg.ID, "chat", msg.ChatJID, "type", msg.Type, "group", msg.IsGroup)
	m.emitInbound(msg)
}
