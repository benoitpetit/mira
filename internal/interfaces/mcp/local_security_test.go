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
