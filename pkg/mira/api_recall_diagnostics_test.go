package mira_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestApplicationRecallWithDiagnosticsDelegatesTraceFlag(t *testing.T) {
	app := newTestApp(t)
	ctx := context.Background()
	stored, err := app.Store(ctx, "the quick brown fox jumps over the lazy dog", "test-wing", nil, nil)
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	time.Sleep(20 * time.Millisecond)

	traced, err := app.RecallWithDiagnostics(ctx, "quick brown fox", 500, "test-wing", nil, nil, nil, true)
	if err != nil {
		t.Fatalf("RecallWithDiagnostics: %v", err)
	}
	if traced.PoolDiagnostics == nil {
		t.Fatal("RecallWithDiagnostics(trace=true) returned no PoolDiagnostics")
	}
	found := false
	for _, id := range traced.PoolDiagnostics.DenseIDs {
		if id == stored.VerbatimID {
			found = true
		}
	}
	if !found {
		t.Fatalf("DenseIDs = %v, missing stored verbatim %s", traced.PoolDiagnostics.DenseIDs, stored.VerbatimID)
	}

	normal, err := app.Recall(ctx, "quick brown fox", 500, "test-wing", nil, nil, nil)
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if normal.PoolDiagnostics != nil {
		t.Fatal("Recall returned PoolDiagnostics without tracing")
	}
	payload, err := json.Marshal(normal)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(payload), "pool_diagnostics") {
		t.Fatalf("normal Recall wire response contains pool_diagnostics: %s", payload)
	}
}
