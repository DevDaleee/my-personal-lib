// Package httplog registra cada requisição HTTP com o slog, no mesmo formato
// (JSON) do resto dos logs. Substitui o middleware.Logger do chi, que escreve texto.
package httplog

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

// Middleware loga método, caminho, status, bytes, duração e o request_id.
// Precisa vir depois do middleware.RequestID (de onde tira o request_id)
// e do middleware.RealIP (que corrige o r.RemoteAddr atrás do Nginx).
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// O http.ResponseWriter não deixa ler o status depois de escrito;
		// o wrapper do chi guarda o status e a quantidade de bytes.
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		// O defer roda mesmo se o handler entrar em pânico (o Recoverer,
		// que vem depois, transforma o pânico em 500).
		defer func() {
			status := ww.Status()
			if status == 0 {
				// Handler não escreveu nada: o net/http responde 200.
				status = http.StatusOK
			}

			level := slog.LevelInfo
			if status >= 500 {
				level = slog.LevelError
			}

			slog.Log(r.Context(), level, "http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
				"remote_ip", r.RemoteAddr,
				"request_id", middleware.GetReqID(r.Context()),
			)
		}()

		next.ServeHTTP(ww, r)
	})
}
