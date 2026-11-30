// Package health implementa o GET /healthz dos dois serviços.
// Diferente do antigo /health ("All good" fixo), ele confere as dependências:
// se o banco ou o NATS não respondem, o serviço não está pronto de verdade.
package health

import (
	"context"
	"log/slog"
	"my-personal-lib/internal/json"
	"net/http"
	"time"
)

// Pinger é o que o handler precisa do banco. O *pgxpool.Pool já tem esse
// método, então satisfaz a interface sem declarar nada (interfaces em Go são
// implícitas). Nos testes, um tipo falso faz o mesmo papel.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Connection é o que o handler precisa do NATS (*nats.Conn tem esse método).
type Connection interface {
	IsConnected() bool
}

// Response é o corpo do /healthz.
type Response struct {
	Status   string `json:"status"`   // "ok" ou "unavailable"
	Database string `json:"database"` // "ok" ou "down"
	NATS     string `json:"nats"`     // "ok" ou "down"
}

// pingTimeout limita quanto o health check espera pelo banco: um health check
// que trava é pior do que um que responde "down".
const pingTimeout = 2 * time.Second

// Handler responde 200 se banco e NATS estão ok, ou 503 se algum falhou.
func Handler(db Pinger, nc Connection) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp := Response{Status: "ok", Database: "ok", NATS: "ok"}
		status := http.StatusOK

		ctx, cancel := context.WithTimeout(r.Context(), pingTimeout)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			slog.Error("health check: database unavailable", "error", err)
			resp.Database = "down"
			resp.Status = "unavailable"
			status = http.StatusServiceUnavailable
		}

		if !nc.IsConnected() {
			slog.Error("health check: nats disconnected")
			resp.NATS = "down"
			resp.Status = "unavailable"
			status = http.StatusServiceUnavailable
		}

		json.Write(w, status, resp)
	}
}
