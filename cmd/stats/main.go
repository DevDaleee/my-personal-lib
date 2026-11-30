package main

import (
	"context"
	"log/slog"
	statsrepo "my-personal-lib/internal/adapters/postgresql/stats/sqlc"
	"my-personal-lib/internal/env"
	"my-personal-lib/internal/events"
	"my-personal-lib/internal/stats"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// @title My-Personal-Bib - Stats-service
// @version 1.0
// @description Estatísticas de leitura: páginas por dia, livros concluídos por mês e sequência de dias lendo.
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

	dsn, err := env.GetRequired("STATS_DBSTRING")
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
		addr: env.GetString("STATS_PORT", ":9091"),
		db: dbConfig{
			dsn: dsn,
		},
		jwtSecret: []byte(jwtSecret),
	}

	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		slog.Error("cannot load timezone", "error", err)
		os.Exit(1)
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

	statsService := stats.NewService(statsrepo.New(conn), conn, loc)
	consumerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	cc, err := stats.StartConsumer(consumerCtx, js, statsService)
	cancel()
	if err != nil {
		slog.Error("cannot start consumer", "error", err)
		os.Exit(1)
	}
	defer cc.Stop()

	slog.Info("Consumer started", "durable", "stats")

	api := application{
		config: cfg,
		db:     conn,
		nc:     nc,
		loc:    loc,
	}

	// Ao voltar do run, os defers acima rodam em ordem inversa: para o
	// consumer (não pega mensagens novas), fecha o NATS e depois o banco.
	if err := api.run(ctx, api.mount()); err != nil {
		// Exit 1 avisa o Docker/systemd que foi uma falha (eles reiniciam o serviço).
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}
