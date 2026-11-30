package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	_ "my-personal-lib/cmd/docs" // registra o spec gerado pelo swag (o import roda o init() do pacote)
	repo "my-personal-lib/internal/adapters/postgresql/books/sqlc"
	"my-personal-lib/internal/auth"
	"my-personal-lib/internal/books"
	messages "my-personal-lib/internal/error"
	"my-personal-lib/internal/health"
	"my-personal-lib/internal/httplog"
	"my-personal-lib/internal/json"
	"my-personal-lib/internal/userctx"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	httpSwagger "github.com/swaggo/http-swagger/v2"
)

func (app *application) mount() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	// Log de cada requisição em JSON, com o request_id (substitui o middleware.Logger do chi).
	r.Use(httplog.Middleware)
	r.Use(middleware.Recoverer)

	r.Use(middleware.Timeout((60 * time.Second)))

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		json.WriteError(w, http.StatusNotFound, messages.ErrNotFound.Error())
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		json.WriteError(w, http.StatusMethodNotAllowed, messages.ErrMethodNotAllowed.Error())
	})

	// Saúde do serviço: confere o banco e o NATS (200 ou 503). Fora do middleware JWT.
	r.Get("/healthz", health.Handler(app.db, app.nc))

	// Documentação Swagger (gerada pelo "swag init" em cmd/docs). Fica fora do
	// middleware JWT, como o /healthz. Abrir em /swagger/index.html.
	r.Get("/swagger/*", httpSwagger.WrapHandler)

	bookService := books.NewService(repo.New(app.db), app.db, app.js)
	bookHandler := books.NewHandler(bookService)
	r.Route("/books", func(r chi.Router) {
		r.Use(userctx.Middleware(app.config.jwt))
		r.Post("/", bookHandler.CreateBook)
		r.Get("/{id}", bookHandler.GetBookByID)
		r.Get("/", bookHandler.GetBookByStatus)
		r.Patch("/{id}/progress", bookHandler.UpdateBookProgress)
	})

	authService := auth.NewService(repo.New(app.db), app.config.jwt)
	authHandler := auth.NewHandler(authService)
	r.Route("/auth", func(r chi.Router) {
		r.Post("/register", authHandler.Register)
		r.Post("/login", authHandler.Login)
	})
	r.Route("/users", func(r chi.Router) {
		r.Use(userctx.Middleware(app.config.jwt))
		r.Get("/me", authHandler.GetMe)
	})

	return r
}

// shutdownTimeout é quanto o servidor espera as requisições em andamento
// terminarem depois de receber o sinal de desligamento.
const shutdownTimeout = 10 * time.Second

// run sobe o servidor e bloqueia até o ctx ser cancelado (SIGINT/SIGTERM)
// ou o servidor falhar. No cancelamento, faz o graceful shutdown: para de
// aceitar conexões novas e espera as atuais terminarem (até shutdownTimeout).
func (app *application) run(ctx context.Context, h http.Handler) error {
	srv := &http.Server{
		Addr:         app.config.addr,
		Handler:      h,
		WriteTimeout: time.Second * 30,
		ReadTimeout:  time.Second * 10,
		IdleTimeout:  time.Minute,
	}

	// ListenAndServe bloqueia; por isso roda numa goroutine e o erro volta por
	// um canal. Buffer 1: a goroutine consegue enviar e terminar mesmo que
	// ninguém esteja lendo o canal naquele momento.
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("Server has started", "addr", app.config.addr)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		// Falhou ao subir (ex.: porta em uso).
		return err
	case <-ctx.Done():
		slog.Info("shutdown signal received, stopping server")
	}

	// Contexto novo: o ctx original já foi cancelado e não serve de prazo.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("server shutdown: %w", err)
	}

	// Depois do Shutdown, o ListenAndServe devolve http.ErrServerClosed: é o esperado.
	if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	slog.Info("server stopped")
	return nil
}

type application struct {
	config config
	db     *pgxpool.Pool
	nc     *nats.Conn
	js     jetstream.JetStream
}
type config struct {
	addr string
	db   dbConfig
	jwt  []byte
}
type dbConfig struct {
	dsn string
}
