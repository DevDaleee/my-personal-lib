package main

import (
	"context"
	"log/slog"
	"my-personal-lib/internal/env"
	"my-personal-lib/internal/events"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// @title My-Personal-Bib - Books-service
// @version 1.0
// @description Swagger do serviço books-service
// @BasePath /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Digite: Bearer <seu token>
func main() {
	// Logs em JSON: cada linha é um objeto com campos nomeados (time, level, msg, ...),
	// fácil de filtrar com ferramentas (ex.: jq, CloudWatch, Azure Monitor).
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	// ctx é cancelado quando chega SIGINT (Ctrl+C) ou SIGTERM (docker stop,
	// systemctl stop). É o gatilho do graceful shutdown no api.run.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_ = godotenv.Load()

	dsn, err := env.GetRequired("GOOSE_DBSTRING")
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	jwtSecret, err := env.GetRequired("JWT_SECRET")
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	if len(jwtSecret) < 32 {
		slog.Error("JWT_SECRET must have at least 32 characters")
		os.Exit(1)
	}

	cfg := config{
		addr: env.GetString("PORT", ":9090"),
		db: dbConfig{
			dsn: dsn,
		},
		jwt: []byte(jwtSecret),
	}

	conn, err := pgxpool.New(ctx, cfg.db.dsn)
	if err != nil {
		slog.Error("cannot create databse pool", "error", err)
		os.Exit(1)
	}
	defer conn.Close()
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = conn.Ping(pingCtx)
	cancel()
	if err != nil {
		slog.Error("cannot connect to database", "error", err)
		os.Exit(1)
	}

	slog.Info("Connected to database")

	natsEnv, err := env.GetRequired("NATS_URL")
	if err != nil {
		slog.Error("invalid nats config", "error", err)
		os.Exit(1)
	}

	nc, err := nats.Connect(natsEnv)
	if err != nil {
		slog.Error("cannot connect to NATS", "error", err)
		os.Exit(1)
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		slog.Error("cannot create JetStream context", "error", err)
		os.Exit(1)
	}

	streamCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = events.EnsureStream(streamCtx, js)
	cancel()
	if err != nil {
		slog.Error("cannot create stream", "error", err)
		os.Exit(1)
	}

	slog.Info("Connected to NATS")

	api := application{
		config: cfg,
		db:     conn,
		nc:     nc,
		js:     js,
	}

	// Ao voltar do run, os defers acima rodam em ordem inversa:
	// fecha a conexão do NATS e depois o pool do banco.
	if err := api.run(ctx, api.mount()); err != nil {
		// Exit 1 avisa o Docker/systemd que foi uma falha (eles reiniciam o serviço).
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}
