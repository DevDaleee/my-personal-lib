package httplog

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
)

func TestMiddleware(t *testing.T) {
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		wantCode  float64
		wantLevel string
		wantBytes float64
	}{
		{
			name: "200 com corpo",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte("hello"))
			},
			wantCode:  200,
			wantLevel: "INFO",
			wantBytes: 5,
		},
		{
			name: "handler sem escrever nada vira 200",
			handler: func(w http.ResponseWriter, r *http.Request) {
			},
			wantCode:  200,
			wantLevel: "INFO",
			wantBytes: 0,
		},
		{
			name: "404 continua INFO",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			wantCode:  404,
			wantLevel: "INFO",
			wantBytes: 0,
		},
		{
			name: "500 vira ERROR",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantCode:  500,
			wantLevel: "ERROR",
			wantBytes: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Troca o logger padrão por um que escreve JSON num buffer.
			var buf bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			defer slog.SetDefault(old)

			// RequestID antes, como no mount() dos serviços.
			h := middleware.RequestID(Middleware(tt.handler))

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/books/123", nil)
			h.ServeHTTP(rec, req)

			var entry map[string]any
			if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
				t.Fatalf("log não é JSON: %v (%q)", err, buf.String())
			}

			if entry["msg"] != "http request" {
				t.Errorf("msg = %v", entry["msg"])
			}
			if entry["level"] != tt.wantLevel {
				t.Errorf("level = %v, want %v", entry["level"], tt.wantLevel)
			}
			if entry["method"] != "GET" || entry["path"] != "/books/123" {
				t.Errorf("method/path = %v %v", entry["method"], entry["path"])
			}
			if entry["status"] != tt.wantCode {
				t.Errorf("status = %v, want %v", entry["status"], tt.wantCode)
			}
			if entry["bytes"] != tt.wantBytes {
				t.Errorf("bytes = %v, want %v", entry["bytes"], tt.wantBytes)
			}
			if id, _ := entry["request_id"].(string); id == "" {
				t.Errorf("request_id vazio")
			}
			if _, ok := entry["duration_ms"]; !ok {
				t.Errorf("duration_ms ausente")
			}
		})
	}
}
