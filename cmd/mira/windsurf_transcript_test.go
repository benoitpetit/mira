package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseWindsurfAssistantResponseUsesLatestTurnAndSkipsToolActions(t *testing.T) {
	transcript := strings.Join([]string{
		`{"type":"user_input","user_input":{"user_response":"older question"}}`,
		`{"type":"planner_response","planner_response":{"response":"Older assistant response"}}`,
		`{"type":"code_action","code_action":{"output":"OLD_TOOL_OUTPUT"}}`,
		`{"type":"user_input","user_input":{"user_response":"current question"}}`,
		`{"type":"planner_response","planner_response":{"response":"I checked the configuration."}}`,
		`{"type":"code_action","code_action":{"output":"TOOL_SECRET=never-capture"}}`,
		`{"type":"planner_response","planner_response":{"response":"The configuration uses a local store."}}`,
	}, "\n")

	got, err := parseWindsurfAssistantResponse([]byte(transcript))
	if err != nil {
		t.Fatalf("parse transcript: %v", err)
	}
	want := "I checked the configuration.\nThe configuration uses a local store."
	if got != want {
		t.Fatalf("assistant response = %q, want %q", got, want)
	}
}

func TestReadWindsurfAssistantResponseRejectsOutsideTranscriptDirectory(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte(`{"type":"planner_response","planner_response":{"response":"not trusted"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readWindsurfAssistantResponseFrom(outside, root); err == nil {
		t.Fatal("read accepted a transcript outside Windsurf's transcript directory")
	}
}
