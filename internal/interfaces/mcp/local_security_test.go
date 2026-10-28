package mcp

import (
	"github.com/mark3labs/mcp-go/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPHTTPRejectsInvalidHost(t *testing.T) {
	h := NewMCPServerHandlerWithAuth(server.NewDefaultServer("test", "1"), "secret")
	req := httptest.NewRequest(http.MethodPost, "http://evil.example:3001/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("invalid host status = %d", rec.Code)
	}
}

func TestMCPHTTPRejectsUnexpectedOrigin(t *testing.T) {
	h := NewMCPServerHandlerWithAuth(server.NewDefaultServer("test", "1"), "secret")
	req := httptest.NewRequest(http.MethodPost, "http://localhost:3001/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("invalid origin status = %d", rec.Code)
	}
}
func TestMCPHTTPWildcardRejectsAttackerHost(t *testing.T) {
	h := NewMCPServerHandlerWithAuth(server.NewDefaultServer("test", "1"), "secret")
	h.bindAddress = ":3001"
	req := httptest.NewRequest(http.MethodPost, "http://evil.example:3001/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer wrong")
	req.Header.Set("Origin", "http://evil.example:3001")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wildcard MCP host status %d", rec.Code)
	}
}
func TestMCPHTTPAcceptsLoopbackAliases(t *testing.T) {
	h := NewMCPServerHandlerWithAuth(server.NewDefaultServer("test", "1"), "secret")
	for _, host := range []string{"localhost:3001", "127.0.0.1:3001", "[::1]:3001"} {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", "http://"+host)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("alias %s rejected: %d", host, rec.Code)
		}
	}
}
func TestMCPHTTPWildcardAllowsAuthenticatedDNS(t *testing.T) {
	h := NewMCPServerHandlerWithAuth(server.NewDefaultServer("test", "1"), "secret")
	h.bindAddress = ":3001"
	req := httptest.NewRequest(http.MethodPost, "http://mira.example:3001/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", "http://mira.example:3001")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("authenticated DNS request status %d", rec.Code)
	}
}
