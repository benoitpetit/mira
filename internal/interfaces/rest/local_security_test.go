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
func TestRESTWildcardRejectsAttackerDashboard(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, ":8080", "secret", nil, 0, 0)
	req := httptest.NewRequest("GET", "http://evil.example:8080/", nil)
	req.Header.Set("Origin", "http://evil.example:8080")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wildcard dashboard status %d", rec.Code)
	}
}
func TestRESTDashboardLoopbackAliasesAndOrigin(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, "localhost:8080", "secret", nil, 0, 0)
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080"} {
		req := httptest.NewRequest("GET", "http://"+host+"/", nil)
		req.Header.Set("Origin", "http://"+host)
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("dashboard alias %s: %d", host, rec.Code)
		}
		req.Header.Set("Origin", "http://evil.example:8080")
		rec = httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("dashboard origin %s: %d", host, rec.Code)
		}
	}
}
func TestRESTWildcardAllowsAuthenticatedDNS(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := NewServer(h, ":8080", "secret", map[string][]string{"reader": {"read"}}, 0, 0)
	req := httptest.NewRequest("POST", "http://mira.example:8080/api/v1/memories", nil)
	req.Header.Set("Authorization", "Bearer reader")
	req.Header.Set("Origin", "http://mira.example:8080")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only token bypassed wing restriction: %d", rec.Code)
	}
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("authenticated DNS request status %d", rec.Code)
	}
}
