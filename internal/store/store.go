// Package store é o banco SQLite próprio do gateway: histórico de mensagens,
// recibos de entrega/leitura e a fila durável do webhook. Ele fica separado do
// banco de sessão do whatsmeow (que tem schema gerenciado pela biblioteca) para
// que uma migração de uma não toque na outra.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // driver SQLite puro Go (sem CGO)
)

// Direções e status de uma mensagem.
const (
	DirectionIn  = "in"
	DirectionOut = "out"

	StatusReceived  = "received"
	StatusSent      = "sent"
	StatusDelivered = "delivered"
	StatusRead      = "read"
	StatusFailed    = "failed"
)

// ErrNotFound é devolvido quando a mensagem não existe (ou está fora da janela).
var ErrNotFound = errors.New("store: mensagem não encontrada")

// Message é uma linha de app_message: uma mensagem enviada ou recebida.
type Message struct {
	ID            string    `json:"id"`
	Direction     string    `json:"direction"`
	ChatJID       string    `json:"chat_jid"`
	ChatPhone     string    `json:"chat_phone,omitempty"`
	SenderJID     string    `json:"sender_jid,omitempty"`
	SenderPhone   string    `json:"sender_phone,omitempty"`
	SenderName    string    `json:"sender_name,omitempty"`
	Type          string    `json:"type"`
	Text          string    `json:"text,omitempty"`
	MediaMIMEType string    `json:"media_mime,omitempty"`
	MediaFilename string    `json:"media_filename,omitempty"`
	MediaSize     int64     `json:"media_size,omitempty"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	ReplyToID     string    `json:"reply_to_id,omitempty"`
	WATimestamp   time.Time `json:"wa_timestamp"`
	CreatedAt     time.Time `json:"created_at"`
}

// Receipt é um recibo de entrega/leitura de uma mensagem enviada.
type Receipt struct {
	Type        string    `json:"type"`
	Participant string    `json:"participant,omitempty"`
	At          time.Time `json:"at"`
}

// OutboxItem é uma entrega de webhook pendente.
type OutboxItem struct {
	ID          int64
	Event       string
	Payload     []byte
	Attempts    int
	NextAt      time.Time
	CreatedAt   time.Time
	LastError   string
	DeliveredAt *time.Time
}

// Store envolve o *sql.DB e expõe só as operações que o gateway usa.
type Store struct {
	db *sql.DB
}

// Open abre (ou cria) o banco e aplica o schema.
func Open(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		path = "gateway.db"
	}
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: abrir %s: %w", path, err)
	}
	// SQLite serializa escritas; poucas conexões evitam "database is locked".
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(0)

	store := &Store{db: db}
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close fecha o banco.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Ping verifica a saúde do banco (usado pelo /readyz).
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS app_message (
  id             TEXT PRIMARY KEY,
  direction      TEXT NOT NULL,
  chat_jid       TEXT NOT NULL,
  chat_phone     TEXT NOT NULL DEFAULT '',
  sender_jid     TEXT NOT NULL DEFAULT '',
  sender_phone   TEXT NOT NULL DEFAULT '',
  sender_name    TEXT NOT NULL DEFAULT '',
  type           TEXT NOT NULL,
  text           TEXT NOT NULL DEFAULT '',
  media_mime     TEXT NOT NULL DEFAULT '',
  media_filename TEXT NOT NULL DEFAULT '',
  media_size     INTEGER NOT NULL DEFAULT 0,
  status         TEXT NOT NULL,
  error          TEXT NOT NULL DEFAULT '',
  reply_to_id    TEXT NOT NULL DEFAULT '',
  wa_timestamp   INTEGER NOT NULL,
  created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS app_message_chat_ts ON app_message (chat_jid, wa_timestamp DESC);
CREATE INDEX IF NOT EXISTS app_message_inbound ON app_message (direction, wa_timestamp DESC);

CREATE TABLE IF NOT EXISTS app_receipt (
  message_id   TEXT NOT NULL,
  receipt_type TEXT NOT NULL,
  participant  TEXT NOT NULL DEFAULT '',
  at           INTEGER NOT NULL,
  PRIMARY KEY (message_id, receipt_type, participant)
);
CREATE INDEX IF NOT EXISTS app_receipt_at ON app_receipt (at DESC);

CREATE TABLE IF NOT EXISTS app_webhook_outbox (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  event        TEXT NOT NULL,
  payload      BLOB NOT NULL,
  attempts     INTEGER NOT NULL DEFAULT 0,
  next_at      INTEGER NOT NULL,
  delivered_at INTEGER,
  last_error   TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS app_webhook_due ON app_webhook_outbox (delivered_at, next_at);

CREATE TABLE IF NOT EXISTS app_kv (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("store: migrar schema: %w", err)
	}
	return nil
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// SaveMessage grava (ou atualiza) uma mensagem.
func (s *Store) SaveMessage(ctx context.Context, m Message) error {
	if m.ID == "" {
		return errors.New("store: mensagem sem id")
	}
	created := m.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_message
		  (id, direction, chat_jid, chat_phone, sender_jid, sender_phone, sender_name,
		   type, text, media_mime, media_filename, media_size, status, error, reply_to_id,
		   wa_timestamp, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET
		   status = excluded.status,
		   error = excluded.error,
		   text = CASE WHEN excluded.text <> '' THEN excluded.text ELSE app_message.text END`,
		m.ID, m.Direction, m.ChatJID, m.ChatPhone, m.SenderJID, m.SenderPhone, m.SenderName,
		m.Type, m.Text, m.MediaMIMEType, m.MediaFilename, m.MediaSize, m.Status, m.Error, m.ReplyToID,
		millis(m.WATimestamp), millis(created))
	if err != nil {
		return fmt.Errorf("store: salvar mensagem %s: %w", m.ID, err)
	}
	return nil
}

// Message devolve uma mensagem e seus recibos.
func (s *Store) Message(ctx context.Context, id string) (Message, []Receipt, error) {
	var m Message
	var waTS, createdAt int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id, direction, chat_jid, chat_phone, sender_jid, sender_phone, sender_name,
		       type, text, media_mime, media_filename, media_size, status, error, reply_to_id,
		       wa_timestamp, created_at
		  FROM app_message WHERE id = ?`, id).
		Scan(&m.ID, &m.Direction, &m.ChatJID, &m.ChatPhone, &m.SenderJID, &m.SenderPhone,
			&m.SenderName, &m.Type, &m.Text, &m.MediaMIMEType, &m.MediaFilename, &m.MediaSize,
			&m.Status, &m.Error, &m.ReplyToID, &waTS, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, nil, ErrNotFound
	}
	if err != nil {
		return Message{}, nil, fmt.Errorf("store: carregar mensagem %s: %w", id, err)
	}
	m.WATimestamp = fromMillis(waTS)
	m.CreatedAt = fromMillis(createdAt)

	rows, err := s.db.QueryContext(ctx, `
		SELECT receipt_type, participant, at FROM app_receipt WHERE message_id = ?
		 ORDER BY at ASC`, id)
	if err != nil {
		return Message{}, nil, fmt.Errorf("store: recibos de %s: %w", id, err)
	}
	defer rows.Close()
	var receipts []Receipt
	for rows.Next() {
		var r Receipt
		var at int64
		if err := rows.Scan(&r.Type, &r.Participant, &at); err != nil {
			return Message{}, nil, err
		}
		r.At = fromMillis(at)
		receipts = append(receipts, r)
	}
	return m, receipts, rows.Err()
}

// AppendReceipt registra um recibo e promove o status da mensagem
// (sent -> delivered -> read).
func (s *Store) AppendReceipt(ctx context.Context, messageID, receiptType, participant string, at time.Time) error {
	if messageID == "" {
		return errors.New("store: recibo sem message id")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_receipt (message_id, receipt_type, participant, at)
		VALUES (?,?,?,?)
		ON CONFLICT (message_id, receipt_type, participant) DO UPDATE SET at = excluded.at`,
		messageID, receiptType, participant, millis(at))
	if err != nil {
		return fmt.Errorf("store: salvar recibo %s: %w", messageID, err)
	}
	var status string
	switch receiptType {
	case "read":
		status = StatusRead
	case "delivered":
		status = StatusDelivered
	default:
		return nil
	}
	// Só promove: nunca rebaixa read para delivered.
	_, err = s.db.ExecContext(ctx, `
		UPDATE app_message SET status = ?
		 WHERE id = ?
		   AND status IN (?, ?)`, status, messageID, StatusSent, StatusDelivered)
	if err != nil {
		return fmt.Errorf("store: atualizar status %s: %w", messageID, err)
	}
	return nil
}

// Inbound devolve mensagens recebidas mais novas que `since` (ou as mais
// recentes quando since é zero), em ordem cronológica.
func (s *Store) Inbound(ctx context.Context, since time.Time, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `
		SELECT id, direction, chat_jid, chat_phone, sender_jid, sender_phone, sender_name,
		       type, text, media_mime, media_filename, media_size, status, error, reply_to_id,
		       wa_timestamp, created_at
		  FROM app_message
		 WHERE direction = 'in'`
	args := []any{}
	if !since.IsZero() {
		query += " AND wa_timestamp > ?"
		args = append(args, millis(since))
	}
	query += " ORDER BY wa_timestamp DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: inbox: %w", err)
	}
	defer rows.Close()
	out := make([]Message, 0, limit)
	for rows.Next() {
		var m Message
		var waTS, createdAt int64
		if err := rows.Scan(&m.ID, &m.Direction, &m.ChatJID, &m.ChatPhone, &m.SenderJID,
			&m.SenderPhone, &m.SenderName, &m.Type, &m.Text, &m.MediaMIMEType,
			&m.MediaFilename, &m.MediaSize, &m.Status, &m.Error, &m.ReplyToID,
			&waTS, &createdAt); err != nil {
			return nil, err
		}
		m.WATimestamp = fromMillis(waTS)
		m.CreatedAt = fromMillis(createdAt)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A query é DESC para pegar as mais novas; a saída é cronológica.
	for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
		out[left], out[right] = out[right], out[left]
	}
	return out, nil
}

// EnqueueWebhook grava um evento para entrega assíncrona.
func (s *Store) EnqueueWebhook(ctx context.Context, event string, payload []byte, at time.Time) error {
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_webhook_outbox (event, payload, attempts, next_at, created_at)
		VALUES (?,?,0,?,?)`, event, payload, millis(at), millis(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("store: enfileirar webhook: %w", err)
	}
	return nil
}

// DueOutbox devolve entregas pendentes prontas para tentar.
func (s *Store) DueOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, event, payload, attempts, next_at, created_at, last_error
		  FROM app_webhook_outbox
		 WHERE delivered_at IS NULL AND next_at <= ?
		 ORDER BY next_at ASC LIMIT ?`, millis(now), limit)
	if err != nil {
		return nil, fmt.Errorf("store: outbox: %w", err)
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var item OutboxItem
		var nextAt, createdAt int64
		if err := rows.Scan(&item.ID, &item.Event, &item.Payload, &item.Attempts,
			&nextAt, &createdAt, &item.LastError); err != nil {
			return nil, err
		}
		item.NextAt = fromMillis(nextAt)
		item.CreatedAt = fromMillis(createdAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

// MarkOutboxDelivered marca a entrega como concluída.
func (s *Store) MarkOutboxDelivered(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE app_webhook_outbox SET delivered_at = ?, last_error = '' WHERE id = ?`,
		millis(time.Now().UTC()), id)
	return err
}

// RescheduleOutbox reagenda uma tentativa frustrada.
func (s *Store) RescheduleOutbox(ctx context.Context, id int64, attempts int, nextAt time.Time, lastErr string) error {
	if len(lastErr) > 500 {
		lastErr = lastErr[:500]
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE app_webhook_outbox SET attempts = ?, next_at = ?, last_error = ? WHERE id = ?`,
		attempts, millis(nextAt), lastErr, id)
	return err
}

// PurgeOutbox apaga entregas concluídas mais antigas que o corte.
func (s *Store) PurgeOutbox(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM app_webhook_outbox WHERE delivered_at IS NOT NULL AND delivered_at < ?`,
		millis(before))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// KVGet lê um valor simples (ex.: metadados da última sessão pareada).
func (s *Store) KVGet(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_kv WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// KVSet grava um valor simples.
func (s *Store) KVSet(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO app_kv (key, value) VALUES (?,?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Counts devolve contadores usados pelo /api/v1/status.
func (s *Store) Counts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for name, query := range map[string]string{
		"inbound":          `SELECT COUNT(*) FROM app_message WHERE direction = 'in'`,
		"outbound":         `SELECT COUNT(*) FROM app_message WHERE direction = 'out'`,
		"webhooks_pending": `SELECT COUNT(*) FROM app_webhook_outbox WHERE delivered_at IS NULL`,
	} {
		var count int64
		if err := s.db.QueryRowContext(ctx, query).Scan(&count); err != nil {
			return nil, err
		}
		out[name] = count
	}
	return out, nil
}

// MarshalJSON é usado em logs de diagnóstico: payload como JSON, não base64.
func (o OutboxItem) MarshalJSON() ([]byte, error) {
	type alias struct {
		ID        int64           `json:"id"`
		Event     string          `json:"event"`
		Payload   json.RawMessage `json:"payload"`
		Attempts  int             `json:"attempts"`
		NextAt    time.Time       `json:"next_at"`
		LastError string          `json:"last_error,omitempty"`
	}
	payload := o.Payload
	if !json.Valid(payload) {
		payload = []byte(`"<binary>"`)
	}
	return json.Marshal(alias{o.ID, o.Event, payload, o.Attempts, o.NextAt, o.LastError})
}
