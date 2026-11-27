package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const maxConversationDatasetBytes = 1 << 30

var locomoSessionKey = regexp.MustCompile(`^session_(\d+)$`)
var locomoEvidenceToken = regexp.MustCompile(`D\d+:\d+`)

const (
	locomoSourceURL      = "https://github.com/snap-research/LoCoMo"
	longMemEvalSourceURL = "https://github.com/xiaowu0162/LongMemEval"
)

// LoadConversationFile adapts a locally supplied upstream benchmark file. It
// never downloads data and requires the caller to record the upstream revision
// and license that apply to the local copy.
func LoadConversationFile(name, path, revision, license string) (Dataset, error) {
	if strings.TrimSpace(path) == "" {
		return Dataset{}, fmt.Errorf("local dataset path is required")
	}
	if strings.TrimSpace(revision) == "" || strings.TrimSpace(license) == "" {
		return Dataset{}, fmt.Errorf("dataset source revision and license are required")
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return Dataset{}, fmt.Errorf("open local dataset: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Dataset{}, fmt.Errorf("stat local dataset: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Dataset{}, fmt.Errorf("local dataset path must be a regular file")
	}
	if info.Size() > maxConversationDatasetBytes {
		return Dataset{}, fmt.Errorf("local dataset exceeds %d-byte limit", maxConversationDatasetBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConversationDatasetBytes+1))
	if err != nil {
		return Dataset{}, fmt.Errorf("read local dataset: %w", err)
	}
	if len(data) > maxConversationDatasetBytes {
		return Dataset{}, fmt.Errorf("local dataset exceeds %d-byte limit", maxConversationDatasetBytes)
	}
	sum := sha256.Sum256(data)
	var dataset Dataset
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "locomo":
		dataset, err = LoadLoCoMo(bytes.NewReader(data))
	case "longmemeval":
		dataset, err = LoadLongMemEval(bytes.NewReader(data))
	case "mira-targeted":
		dataset, err = LoadDataset(bytes.NewReader(data))
		if err == nil && (dataset.Name != "mira-targeted" || dataset.Provenance == nil || !dataset.Provenance.InternalDiagnostic) {
			err = fmt.Errorf("local dataset is not marked as a MIRA internal diagnostic")
		}
	default:
		return Dataset{}, fmt.Errorf("unsupported conversation dataset %q", name)
	}
	if err != nil {
		return Dataset{}, err
	}
	provenance := &DatasetProvenance{Revision: revision, License: license, SHA256: hex.EncodeToString(sum[:])}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "locomo":
		provenance.SourceURL = locomoSourceURL
		dataset.Version = revision
	case "longmemeval":
		provenance.SourceURL = longMemEvalSourceURL
		dataset.Version = revision
	case "mira-targeted":
		provenance.SourceURL = "internal"
		provenance.InternalDiagnostic = true
	}
	dataset.Provenance = provenance
	return dataset, nil
}

// LoadLoCoMo adapts the official locomo10.json conversation and evidence
// structure. QA answers are intentionally not part of the decoded types.
func LoadLoCoMo(r io.Reader) (Dataset, error) {
	var samples []struct {
		SampleID     string                     `json:"sample_id"`
		Conversation map[string]json.RawMessage `json:"conversation"`
		QA           []struct {
			Question string   `json:"question"`
			Evidence []string `json:"evidence"`
		} `json:"qa"`
	}
	if err := decodeConversationJSON(r, &samples); err != nil {
		return Dataset{}, fmt.Errorf("decode LoCoMo dataset: %w", err)
	}
	dataset := Dataset{SchemaVersion: DatasetSchemaVersion, Name: "locomo", Version: "local", Memories: []Memory{}, Queries: []Query{}, Judgments: []Judgment{}}
	for sampleIndex, sample := range samples {
		sampleID := strings.TrimSpace(sample.SampleID)
		if sampleID == "" {
			return Dataset{}, fmt.Errorf("LoCoMo sample[%d] has no sample_id", sampleIndex)
		}
		wing := conversationStoreIdentifier("locomo", sampleID)
		dialogueTurns := make(map[string]string)
		sessionKeys := make([]string, 0, len(sample.Conversation))
		for key := range sample.Conversation {
			if locomoSessionKey.MatchString(key) {
				sessionKeys = append(sessionKeys, key)
			}
		}
		sort.Slice(sessionKeys, func(i, j int) bool {
			a, _ := strconv.Atoi(strings.TrimPrefix(sessionKeys[i], "session_"))
			b, _ := strconv.Atoi(strings.TrimPrefix(sessionKeys[j], "session_"))
			return a < b
		})
		for _, sessionKey := range sessionKeys {
			var turns []struct {
				Speaker string `json:"speaker"`
				ID      string `json:"dia_id"`
				Text    string `json:"text"`
			}
			if err := json.Unmarshal(sample.Conversation[sessionKey], &turns); err != nil {
				return Dataset{}, fmt.Errorf("LoCoMo sample %q %s: %w", sampleID, sessionKey, err)
			}
			for turnIndex, turn := range turns {
				id := strings.TrimSpace(turn.ID)
				if id == "" || strings.TrimSpace(turn.Text) == "" {
					return Dataset{}, fmt.Errorf("LoCoMo sample %q %s turn[%d] requires dia_id and text", sampleID, sessionKey, turnIndex)
				}
				memoryID := sampleID + "/" + id
				content := conversationTurnContent(turn.Speaker, turn.Text)
				dataset.Memories = append(dataset.Memories, Memory{ID: memoryID, Content: content, SessionID: sampleID + "/" + sessionKey, Wing: wing, Room: conversationStoreIdentifier("turn", id)})
				dialogueTurns[id] = memoryID
			}
		}
		if len(dialogueTurns) == 0 {
			return Dataset{}, fmt.Errorf("LoCoMo sample %q has no conversation turns", sampleID)
		}
		for qaIndex, qa := range sample.QA {
			if strings.TrimSpace(qa.Question) == "" {
				return Dataset{}, fmt.Errorf("LoCoMo sample %q qa[%d] has no question", sampleID, qaIndex)
			}
			if len(qa.Evidence) == 0 {
				dataset.ExcludedQueries++
				continue
			}
			queryID := fmt.Sprintf("%s/q%d", sampleID, qaIndex+1)
			evidenceIDs, valid := splitLoCoMoEvidence(qa.Evidence)
			if !valid {
				dataset.ExcludedQueries++
				continue
			}
			seen := make(map[string]struct{}, len(evidenceIDs))
			judgments := make([]Judgment, 0, len(evidenceIDs))
			for _, evidenceID := range evidenceIDs {
				memoryID, exists := dialogueTurns[evidenceID]
				if !exists {
					valid = false
					break
				}
				if _, exists := seen[memoryID]; exists {
					valid = false
					break
				}
				seen[memoryID] = struct{}{}
				judgments = append(judgments, Judgment{QueryID: queryID, MemoryID: memoryID, Grade: 2})
			}
			if !valid {
				dataset.ExcludedQueries++
				continue
			}
			dataset.Queries = append(dataset.Queries, Query{ID: queryID, Text: qa.Question, Language: "en", Wing: wing, Budget: 1024})
			dataset.Judgments = append(dataset.Judgments, judgments...)
		}
	}
	if err := ValidateDataset(dataset); err != nil {
		return Dataset{}, fmt.Errorf("adapt LoCoMo dataset: %w", err)
	}
	return dataset, nil
}

func conversationStoreIdentifier(prefix, sourceID string) string {
	var builder strings.Builder
	builder.Grow(len(prefix) + len(sourceID) + 1)
	builder.WriteString(prefix)
	builder.WriteByte('-')
	for _, r := range sourceID {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			builder.WriteRune(r)
		} else {
			builder.WriteByte('-')
		}
	}
	return builder.String()
}

func splitLoCoMoEvidence(groups []string) ([]string, bool) {
	var ids []string
	for _, group := range groups {
		last := 0
		matches := locomoEvidenceToken.FindAllStringIndex(group, -1)
		if len(matches) == 0 {
			return nil, false
		}
		for _, match := range matches {
			if strings.Trim(group[last:match[0]], " ;,\t\r\n") != "" {
				return nil, false
			}
			ids = append(ids, group[match[0]:match[1]])
			last = match[1]
		}
		if strings.Trim(group[last:], " ;,\t\r\n") != "" {
			return nil, false
		}
	}
	return ids, len(ids) > 0
}

// LoadLongMemEval adapts a local LongMemEval JSON array. Only haystack sessions
// and their IDs are decoded; answer strings are omitted by design.
func LoadLongMemEval(r io.Reader) (Dataset, error) {
	var cases []struct {
		QuestionID         string   `json:"question_id"`
		Question           string   `json:"question"`
		HaystackSessionIDs []string `json:"haystack_session_ids"`
		HaystackSessions   [][]struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"haystack_sessions"`
		AnswerSessionIDs []string `json:"answer_session_ids"`
	}
	if err := decodeConversationJSON(r, &cases); err != nil {
		return Dataset{}, fmt.Errorf("decode LongMemEval dataset: %w", err)
	}
	dataset := Dataset{SchemaVersion: DatasetSchemaVersion, Name: "longmemeval", Version: "local", Memories: []Memory{}, Queries: []Query{}, Judgments: []Judgment{}}
	for caseIndex, item := range cases {
		questionID := strings.TrimSpace(item.QuestionID)
		if questionID == "" || strings.TrimSpace(item.Question) == "" {
			return Dataset{}, fmt.Errorf("LongMemEval case[%d] requires question_id and question", caseIndex)
		}
		if len(item.HaystackSessionIDs) != len(item.HaystackSessions) {
			return Dataset{}, fmt.Errorf("LongMemEval query %q has %d session IDs but %d sessions", questionID, len(item.HaystackSessionIDs), len(item.HaystackSessions))
		}
		abstention := strings.HasSuffix(strings.ToLower(questionID), "_abs") || len(item.AnswerSessionIDs) == 0
		if abstention {
			dataset.ExcludedQueries++
			continue
		}
		wing := conversationStoreIdentifier("longmemeval", questionID)
		memoryIDs := make(map[string]string, len(item.HaystackSessionIDs))
		memoryContents := make(map[string]string, len(item.HaystackSessionIDs))
		for sessionIndex, sessionID := range item.HaystackSessionIDs {
			sessionID = strings.TrimSpace(sessionID)
			if sessionID == "" {
				return Dataset{}, fmt.Errorf("LongMemEval query %q has empty session ID at index %d", questionID, sessionIndex)
			}
			var turns []string
			for _, turn := range item.HaystackSessions[sessionIndex] {
				if strings.TrimSpace(turn.Content) == "" {
					continue
				}
				turns = append(turns, conversationTurnContent(turn.Role, turn.Content))
			}
			if len(turns) == 0 {
				return Dataset{}, fmt.Errorf("LongMemEval query %q session %q has no content", questionID, sessionID)
			}
			content := strings.Join(turns, "\n")
			if _, duplicate := memoryIDs[sessionID]; duplicate {
				if memoryContents[sessionID] != content {
					return Dataset{}, fmt.Errorf("LongMemEval query %q has conflicting duplicate session ID %q", questionID, sessionID)
				}
				continue
			}
			memoryID := questionID + "/" + sessionID
			memoryIDs[sessionID] = memoryID
			memoryContents[sessionID] = content
			dataset.Memories = append(dataset.Memories, Memory{ID: memoryID, Content: content, SessionID: memoryID, Wing: wing, Room: conversationStoreIdentifier("session", sessionID)})
		}
		queryID := questionID
		dataset.Queries = append(dataset.Queries, Query{ID: queryID, Text: item.Question, Language: "en", Wing: wing, Budget: 1024})
		seen := make(map[string]struct{}, len(item.AnswerSessionIDs))
		for _, evidenceSessionID := range item.AnswerSessionIDs {
			memoryID, exists := memoryIDs[evidenceSessionID]
			if !exists {
				return Dataset{}, fmt.Errorf("LongMemEval query %q references unknown evidence session %q", queryID, evidenceSessionID)
			}
			if _, exists := seen[memoryID]; exists {
				return Dataset{}, fmt.Errorf("LongMemEval query %q contains duplicate evidence session %q", queryID, evidenceSessionID)
			}
			seen[memoryID] = struct{}{}
			dataset.Judgments = append(dataset.Judgments, Judgment{QueryID: queryID, MemoryID: memoryID, Grade: 2})
		}
	}
	if err := ValidateDataset(dataset); err != nil {
		return Dataset{}, fmt.Errorf("adapt LongMemEval dataset: %w", err)
	}
	return dataset, nil
}

func conversationTurnContent(speaker, text string) string {
	speaker = strings.TrimSpace(speaker)
	text = strings.TrimSpace(text)
	if speaker == "" {
		return text
	}
	return speaker + ": " + text
}

func decodeConversationJSON(r io.Reader, dest any) error {
	decoder := json.NewDecoder(r)
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return fmt.Errorf("trailing data: %w", err)
	}
	return nil
}
