package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatalf("abrir store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSaveAndLoadMessage(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	message := Message{
		ID: "m1", Direction: DirectionOut, ChatJID: "5511999998888@s.whatsapp.net",
		ChatPhone: "5511999998888", Type: "text", Text: "oi", Status: StatusSent,
		WATimestamp: now, CreatedAt: now,
	}
	if err := st.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	loaded, receipts, err := st.Message(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Text != "oi" || loaded.Status != StatusSent {
		t.Fatalf("mensagem inesperada: %+v", loaded)
	}
	if len(receipts) != 0 {
		t.Fatalf("esperava nenhum recibo: %+v", receipts)
	}
	if _, _, err := st.Message(ctx, "nao-existe"); err != ErrNotFound {
		t.Fatalf("esperava ErrNotFound, veio %v", err)
	}
}

func TestReceiptsPromoteStatus(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if err := st.SaveMessage(ctx, Message{
		ID: "m2", Direction: DirectionOut, ChatJID: "x@s.whatsapp.net", Type: "text",
		Status: StatusSent, WATimestamp: time.Now().UTC(), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendReceipt(ctx, "m2", "delivered", "5511999998888@s.whatsapp.net", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	loaded, receipts, err := st.Message(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != StatusDelivered {
		t.Fatalf("status após delivered: %q", loaded.Status)
	}
	if len(receipts) != 1 {
		t.Fatalf("esperava 1 recibo: %+v", receipts)
	}
	if err := st.AppendReceipt(ctx, "m2", "read", "5511999998888@s.whatsapp.net", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = st.Message(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != StatusRead {
		t.Fatalf("status após read: %q", loaded.Status)
	}
	// received é atualização que não promove status.
	if err := st.AppendReceipt(ctx, "m2", "sender", "x", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	loaded, _, _ = st.Message(ctx, "m2")
	if loaded.Status != StatusRead {
		t.Fatalf("status mudou indevidamente: %q", loaded.Status)
	}
}

func TestInboundOrderingAndFilter(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	for index, id := range []string{"in-1", "in-2", "in-3"} {
		if err := st.SaveMessage(ctx, Message{
			ID: id, Direction: DirectionIn, ChatJID: "c@s.whatsapp.net", Type: "text",
			Text: id, Status: StatusReceived,
			WATimestamp: base.Add(time.Duration(index) * time.Minute),
			CreatedAt:   base,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Mensagem de saída não aparece no inbox.
	if err := st.SaveMessage(ctx, Message{
		ID: "out-1", Direction: DirectionOut, ChatJID: "c@s.whatsapp.net", Type: "text",
		Status: StatusSent, WATimestamp: base.Add(10 * time.Minute), CreatedAt: base,
	}); err != nil {
		t.Fatal(err)
	}

	all, err := st.Inbound(ctx, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("esperava 3 mensagens, veio %d", len(all))
	}
	if all[0].ID != "in-1" || all[2].ID != "in-3" {
		t.Fatalf("ordem inesperada: %+v", all)
	}

	after, err := st.Inbound(ctx, all[0].WATimestamp, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 {
		t.Fatalf("esperava 2 após o primeiro, veio %d", len(after))
	}
}

func TestOutboxLifecycle(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.EnqueueWebhook(ctx, "message.received", []byte(`{"x":1}`), now); err != nil {
		t.Fatal(err)
	}
	due, err := st.DueOutbox(ctx, now.Add(time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].Event != "message.received" {
		t.Fatalf("outbox inesperado: %+v", due)
	}
	if err := st.RescheduleOutbox(ctx, due[0].ID, 1, now.Add(time.Minute), "falhou"); err != nil {
		t.Fatal(err)
	}
	due, _ = st.DueOutbox(ctx, now.Add(time.Second), 10)
	if len(due) != 0 {
		t.Fatalf("evento reagendado não deveria estar due: %+v", due)
	}
	due, _ = st.DueOutbox(ctx, now.Add(2*time.Minute), 10)
	if len(due) != 1 || due[0].Attempts != 1 {
		t.Fatalf("evento deveria estar due com 1 tentativa: %+v", due)
	}
	if err := st.MarkOutboxDelivered(ctx, due[0].ID); err != nil {
		t.Fatal(err)
	}
	due, _ = st.DueOutbox(ctx, now.Add(3*time.Minute), 10)
	if len(due) != 0 {
		t.Fatalf("entregue não deveria voltar: %+v", due)
	}
}

func TestKVAndCounts(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if value, ok, err := st.KVGet(ctx, "k"); err != nil || ok || value != "" {
		t.Fatalf("kv vazio inesperado: %q %v %v", value, ok, err)
	}
	if err := st.KVSet(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	value, ok, err := st.KVGet(ctx, "k")
	if err != nil || !ok || value != "v" {
		t.Fatalf("kv inesperado: %q %v %v", value, ok, err)
	}
	counts, err := st.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"inbound", "outbound", "webhooks_pending"} {
		if _, exists := counts[key]; !exists {
			t.Fatalf("contador %q ausente: %v", key, counts)
		}
	}
}
