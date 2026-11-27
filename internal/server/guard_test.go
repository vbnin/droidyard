package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHostGuard(t *testing.T) {
	m := newTestManager(t)
	allowed := []string{
		"127.0.0.1:9001",
		"127.0.0.1",
		"localhost:9001",
		"LOCALHOST:9001",
		"localhost",
		"[::1]:9001",
		"::1",
		"127.0.0.2:9001",
	}
	rejected := []string{
		"evil.example:9001",
		"evil.example",
		"localhost.evil.example:9001",
		"127.0.0.1.nip.io:9001",
		"192.168.1.5:9001",
		"0.0.0.0:9001",
		"",
	}
	for _, host := range allowed {
		req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("Host %q: got %d, want 200", host, rec.Code)
		}
	}
	for _, host := range rejected {
		req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Host %q: got %d, want 403", host, rec.Code)
		}
	}
}

func TestHostGuardAppliesToIndex(t *testing.T) {
	m := newTestManager(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "attacker.example"
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("index with foreign Host: got %d, want 403", rec.Code)
	}
}

func TestOriginGuard(t *testing.T) {
	cases := []struct {
		name   string
		method string
		origin string
		want   int
	}{
		{"no origin", http.MethodPost, "", http.StatusOK},
		{"same origin", http.MethodPost, "http://127.0.0.1:9001", http.StatusOK},
		{"different host name", http.MethodPost, "http://localhost:9001", http.StatusForbidden},
		{"other site", http.MethodPost, "http://evil.example", http.StatusForbidden},
		{"other port", http.MethodPost, "http://127.0.0.1:9002", http.StatusForbidden},
		{"null origin", http.MethodPost, "null", http.StatusForbidden},
		{"unparsable origin", http.MethodPost, "://bad", http.StatusForbidden},
		{"cross-origin GET passes", http.MethodGet, "http://evil.example", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t)
			headers := map[string]string{}
			if tc.origin != "" {
				headers["Origin"] = tc.origin
			}
			path := "/api/config"
			body := `{"maxRunning":2}`
			if tc.method == http.MethodGet {
				path = "/api/devices"
				body = ""
			}
			rec := call(t, m, tc.method, path, body, headers)
			if rec.Code != tc.want {
				t.Errorf("status: got %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusForbidden && !strings.Contains(rec.Body.String(), "forbidden") {
				t.Errorf("forbidden response lacks a message: %q", rec.Body.String())
			}
		})
	}
}
