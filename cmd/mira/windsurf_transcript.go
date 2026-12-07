package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxWindsurfTranscriptBytes = 8 << 20

func readWindsurfAssistantResponse(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home for Windsurf transcript: %w", err)
	}
	return readWindsurfAssistantResponseFrom(path, filepath.Join(home, ".windsurf", "transcripts"))
}

func readWindsurfAssistantResponseFrom(path, transcriptDir string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("windsurf transcript path must be absolute")
	}
	root, err := filepath.EvalSymlinks(transcriptDir)
	if err != nil {
		return "", fmt.Errorf("resolve Windsurf transcript directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve Windsurf transcript: %w", err)
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("windsurf transcript must be inside %q", transcriptDir)
	}

	file, err := os.Open(resolved)
	if err != nil {
		return "", fmt.Errorf("open Windsurf transcript: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect Windsurf transcript: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxWindsurfTranscriptBytes {
		return "", fmt.Errorf("windsurf transcript must be a regular file no larger than %d bytes", maxWindsurfTranscriptBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxWindsurfTranscriptBytes+1))
	if err != nil {
		return "", fmt.Errorf("read Windsurf transcript: %w", err)
	}
	if len(data) > maxWindsurfTranscriptBytes {
		return "", fmt.Errorf("windsurf transcript exceeds %d bytes", maxWindsurfTranscriptBytes)
	}
	return parseWindsurfAssistantResponse(data)
}

func parseWindsurfAssistantResponse(data []byte) (string, error) {
	type transcriptEntry struct {
		Type            string `json:"type"`
		PlannerResponse struct {
			Response string `json:"response"`
		} `json:"planner_response"`
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), maxWindsurfTranscriptBytes)
	var responses []string
	sawUserInput := false
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var entry transcriptEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return "", fmt.Errorf("parse Windsurf transcript entry: %w", err)
		}
		switch entry.Type {
		case "user_input":
			sawUserInput = true
			responses = nil
		case "planner_response":
			response := strings.TrimSpace(entry.PlannerResponse.Response)
			if response == "" {
				continue
			}
			if sawUserInput {
				responses = append(responses, response)
			} else {
				// Older transcript variants may omit user_input records. In that
				// case retain only the latest assistant message, never old turns.
				responses = []string{response}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read Windsurf transcript entries: %w", err)
	}
	return strings.Join(responses, "\n"), nil
}
