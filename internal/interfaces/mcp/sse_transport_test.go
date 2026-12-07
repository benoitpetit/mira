package mcp

import (
	"bufio"
	"context"
	"github.com/mark3labs/mcp-go/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSESecurityAndExchange(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), "127.0.0.1:9999", "secret")
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer func() {
		if err := s.Shutdown(context.Background()); err != nil {
			t.Errorf("shut down SSE server: %v", err)
		}
	}()
	for _, tc := range []struct {
		host, origin, token string
		want                int
	}{
		{"evil.example:9999", "", "secret", 403},
		{"127.0.0.1:9999", "http://evil.example", "secret", 403},
		{"127.0.0.1:9999", "", "", 401},
		{"127.0.0.1:9999", "", "wrong", 401},
	} {
		req, _ := http.NewRequest("GET", ts.URL+"/sse", nil)
		req.Host = tc.host
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%+v: got %d", tc, resp.StatusCode)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/sse", nil)
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "event: endpoint" {
		t.Fatal("missing endpoint event")
	}
	if !scanner.Scan() {
		t.Fatal("missing endpoint data")
	}
	endpoint := strings.TrimPrefix(scanner.Text(), "data: http://127.0.0.1:9999")
	post, _ := http.NewRequest("POST", ts.URL+endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	post.Host = "127.0.0.1:9999"
	post.Header.Set("Authorization", "Bearer secret")
	posted, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	posted.Body.Close()
	if posted.StatusCode != 202 {
		t.Fatalf("message status %d", posted.StatusCode)
	}
	if !scanner.Scan() || scanner.Text() != "" || !scanner.Scan() || scanner.Text() != "event: message" || !scanner.Scan() || !strings.Contains(scanner.Text(), `"id":1`) {
		t.Fatal("missing response event")
	}
}
func TestSSERejectsAdmissionAfterShutdown(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), "127.0.0.1:9999", "secret")
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest("GET", "http://127.0.0.1:9999/sse", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { s.ServeHTTP(rec, req); close(done) }()
	select {
	case <-done:
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("after shutdown: %d", rec.Code)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("stream admitted after shutdown")
	}
}
func TestSSEConcurrentShutdownStopsStreams(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), "127.0.0.1:9999", "secret")
	ts := httptest.NewServer(s)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ready := make(chan struct{})
	done := make(chan struct{}, 16)
	for i := 0; i < 16; i++ {
		go func() {
			<-ready
			req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/sse", nil)
			req.Host = "127.0.0.1:9999"
			req.Header.Set("Authorization", "Bearer secret")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			done <- struct{}{}
		}()
	}
	close(ready)
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- s.Shutdown(ctx) }()
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("shutdown did not return")
	}
	for i := 0; i < 16; i++ {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("request remained blocked after shutdown")
		}
	}
}
func TestSSEWildcardRejectsAttackerHost(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), ":9999", "secret")
	req := httptest.NewRequest("GET", "http://evil.example:9999/sse", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	req.Header.Set("Origin", "http://evil.example:9999")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wildcard SSE host status %d", rec.Code)
	}
}
func TestSSEAcceptsLoopbackAliases(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), "127.0.0.1:9999", "secret")
	for _, host := range []string{"localhost:9999", "127.0.0.1:9999", "[::1]:9999"} {
		req := httptest.NewRequest("POST", "http://"+host+"/sse", nil)
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", "http://"+host)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("alias %s rejected: %d", host, rec.Code)
		}
	}
}

func TestSSEWildcardAllowsAuthenticatedDNS(t *testing.T) {
	s := NewSSEServer(server.NewDefaultServer("test", "1"), ":9999", "secret")
	req := httptest.NewRequest("POST", "http://mira.example:9999/sse", nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", "http://mira.example:9999")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("authenticated DNS status %d", rec.Code)
	}
}
