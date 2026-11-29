// Command whatsapp-gateway é o serviço HTTP que conecta um número de WhatsApp
// (via whatsmeow) ao woorkspace. Ele é um projeto separado: sobe no Dokploy,
// expõe uma API com API key e se integra ao módulo de Integrações do woorkspace
// pelo documento OpenAPI servido em /openapi.yaml.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jmjp/woorkspace-whatsapp/internal/api"
	"github.com/jmjp/woorkspace-whatsapp/internal/config"
	"github.com/jmjp/woorkspace-whatsapp/internal/logging"
	"github.com/jmjp/woorkspace-whatsapp/internal/store"
	"github.com/jmjp/woorkspace-whatsapp/internal/wa"
	"github.com/jmjp/woorkspace-whatsapp/internal/webhook"
)

// version é sobrescrita no build: -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	if err := run(); err != nil {
		// Loga em JSON quando o logger já existe; senão, usa o stderr simples.
		fmt.Fprintf(os.Stderr, "whatsapp-gateway: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logging.New(cfg.LogLevel, os.Stdout)
	log.Info("iniciando whatsapp-gateway", "version", version, "addr", cfg.Addr)

	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return fmt.Errorf("criar diretório de dados %s: %w", cfg.DataDir, err)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	gatewayStore, err := store.Open(rootCtx, cfg.GatewayDB)
	if err != nil {
		return err
	}
	defer func() {
		if err := gatewayStore.Close(); err != nil {
			log.Warn("falha ao fechar o banco do gateway", "err", err)
		}
	}()

	dispatcher := webhook.New(webhook.Options{
		Store:   gatewayStore,
		URL:     cfg.WebhookURL,
		Secret:  cfg.WebhookSecret,
		Headers: cfg.WebhookHeaders,
		Events:  cfg.WebhookEvents,
		Log:     log,
	})

	manager, err := wa.New(rootCtx, wa.Options{
		DBPath:   cfg.WhatsAppDB,
		Log:      log,
		AutoPair: cfg.AutoPair,
		Hooks: wa.Hooks{
			OnInbound: func(ctx context.Context, msg wa.Inbound) {
				recordInbound(ctx, gatewayStore, dispatcher, log, msg)
			},
			OnReceipt: func(ctx context.Context, receipt wa.ReceiptEvent) {
				recordReceipt(ctx, gatewayStore, dispatcher, log, receipt)
			},
			OnState: func(ctx context.Context, snap wa.Snapshot) {
				if err := dispatcher.Enqueue(ctx, "connection.updated", snap); err != nil {
					log.Warn("falha ao enfileirar evento de conexão", "err", err)
				}
			},
		},
		Limits: wa.Limits{
			MaxMediaBytes: cfg.MaxMediaBytes,
			MaxTextChars:  cfg.MaxTextChars,
			MediaTimeout:  cfg.MediaTimeout,
			SendTimeout:   cfg.SendTimeout,
			AllowHTTP:     cfg.AllowHTTPMedia,
		},
	})
	if err != nil {
		return err
	}
	defer manager.Close()
	manager.Start(rootCtx)

	go dispatcher.Run(rootCtx)

	server := api.New(api.Options{
		Config:    cfg,
		WhatsApp:  manager,
		Store:     gatewayStore,
		Webhook:   dispatcher,
		OpenAPI:   openAPIDocument(),
		Log:       log,
		StartedAt: time.Now(),
		Version:   version,
	})
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("HTTP pronto", "addr", cfg.Addr, "public_base", cfg.PublicBaseURL)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return fmt.Errorf("servidor HTTP: %w", err)
	case <-rootCtx.Done():
	}

	log.Info("encerrando", "reason", "sinal recebido")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("shutdown HTTP incompleto", "err", err)
	}
	log.Info("encerrado")
	return nil
}

// openAPIDocument devolve o documento embutido pelo pacote api (exposto para o
// main montar o servidor sem depender de detalhes internos).
func openAPIDocument() []byte {
	return api.OpenAPIDocument()
}

// recordInbound grava a mensagem recebida e publica o evento no webhook.
func recordInbound(ctx context.Context, st *store.Store, dispatcher *webhook.Dispatcher,
	log *slog.Logger, msg wa.Inbound) {
	message := store.Message{
		ID:            msg.ID,
		Direction:     store.DirectionIn,
		ChatJID:       msg.ChatJID,
		ChatPhone:     msg.ChatPhone,
		SenderJID:     msg.SenderJID,
		SenderPhone:   msg.SenderPhone,
		SenderName:    msg.SenderName,
		Type:          msg.Type,
		Text:          msg.Text,
		MediaMIMEType: msg.MediaMIMEType,
		MediaFilename: msg.MediaFilename,
		MediaSize:     msg.MediaSize,
		Status:        store.StatusReceived,
		ReplyToID:     msg.ReplyToID,
		WATimestamp:   msg.Timestamp,
		CreatedAt:     time.Now().UTC(),
	}
	if err := st.SaveMessage(ctx, message); err != nil {
		log.Warn("falha ao gravar mensagem recebida", "id", msg.ID, "err", err)
	}
	if err := dispatcher.Enqueue(ctx, "message.received", msg); err != nil {
		log.Warn("falha ao enfileirar mensagem recebida", "id", msg.ID, "err", err)
	}
}

// recordReceipt grava os recibos e publica um evento agregado.
func recordReceipt(ctx context.Context, st *store.Store, dispatcher *webhook.Dispatcher,
	log *slog.Logger, receipt wa.ReceiptEvent) {
	for _, id := range receipt.MessageIDs {
		if err := st.AppendReceipt(ctx, id, receipt.Type, receipt.Participant, receipt.Timestamp); err != nil {
			log.Warn("falha ao gravar recibo", "id", id, "err", err)
		}
	}
	if err := dispatcher.Enqueue(ctx, "message.receipt", receipt); err != nil {
		log.Warn("falha ao enfileirar recibo", "err", err)
	}
}
