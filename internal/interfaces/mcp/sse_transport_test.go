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
	defer s.Shutdown(context.Background())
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
