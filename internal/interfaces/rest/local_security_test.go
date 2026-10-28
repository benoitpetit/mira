package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRESTRejectsDNSRebindingHost(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, "localhost:8080", "secret", nil, 0, 0)
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:8080/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("invalid host status %d", rec.Code)
	}
}
func TestRESTDashboardLoadsWithoutTokenOnValidHost(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, "localhost:8080", "secret", nil, 0, 0)
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/", nil)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard status %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/v1/status", nil)
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("private API status %d", rec.Code)
	}
}
func TestRESTWingTokensRemainRestricted(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, "localhost:8080", "master", map[string][]string{"reader": {"read"}}, 0, 0)
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/v1/memories", nil)
	req.Header.Set("Authorization", "Bearer reader")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only token write status %d", rec.Code)
	}
}
