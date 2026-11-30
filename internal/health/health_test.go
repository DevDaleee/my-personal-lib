package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(ctx context.Context) error { return f.err }

type fakeNATS struct{ connected bool }

func (f fakeNATS) IsConnected() bool { return f.connected }

func TestHandler(t *testing.T) {
	tests := []struct {
		name       string
		dbErr      error
		connected  bool
		wantStatus int
		want       Response
	}{
		{
			name:       "tudo ok",
			connected:  true,
			wantStatus: http.StatusOK,
			want:       Response{Status: "ok", Database: "ok", NATS: "ok"},
		},
		{
			name:       "banco fora do ar",
			dbErr:      errors.New("connection refused"),
			connected:  true,
			wantStatus: http.StatusServiceUnavailable,
			want:       Response{Status: "unavailable", Database: "down", NATS: "ok"},
		},
		{
			name:       "nats desconectado",
			connected:  false,
			wantStatus: http.StatusServiceUnavailable,
			want:       Response{Status: "unavailable", Database: "ok", NATS: "down"},
		},
		{
			name:       "os dois fora do ar",
			dbErr:      errors.New("timeout"),
			connected:  false,
			wantStatus: http.StatusServiceUnavailable,
			want:       Response{Status: "unavailable", Database: "down", NATS: "down"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := Handler(fakeDB{err: tt.dbErr}, fakeNATS{connected: tt.connected})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}

			var got Response
			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if got != tt.want {
				t.Errorf("body = %+v, want %+v", got, tt.want)
			}
		})
	}
}
