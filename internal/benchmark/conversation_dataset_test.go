package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const locomoFixture = `[
  {
    "sample_id":"fixture-1",
    "conversation":{
      "speaker_a":"Alice",
      "speaker_b":"Bob",
      "session_1_date_time":"1 January 2025",
      "session_1":[
        {"speaker":"Alice","dia_id":"D1:1","text":"I prefer tea."},
        {"speaker":"Bob","dia_id":"D1:2","text":"We will meet on Friday."}
      ]
    },
    "qa":[
      {"question":"What does Alice prefer?","answer":"PRIVATE_GOLD_LOCOMO","evidence":["D1:1"],"category":1}
    ]
  }
]`

const longMemEvalFixture = `[
  {
    "question_id":"fixture-q1",
    "question_type":"single-session-user",
    "question":"Which topic did the user choose?",
    "answer":"PRIVATE_GOLD_LONGMEMEVAL",
    "haystack_session_ids":["s1","s2"],
    "haystack_dates":["2025-01-01","2025-01-02"],
    "haystack_sessions":[
      [{"role":"user","content":"I chose astronomy."},{"role":"assistant","content":"I will remember that."}],
      [{"role":"user","content":"The weather is sunny."}]
    ],
    "answer_session_ids":["s1"]
  },
  {
    "question_id":"fixture-q2_abs",
    "question_type":"abstention",
    "question":"What color is the user's submarine?",
    "answer":"PRIVATE_ABSTENTION_GOLD",
    "haystack_session_ids":["s3"],
    "haystack_dates":["2025-01-03"],
    "haystack_sessions":[[{"role":"user","content":"I enjoy astronomy."}]],
    "answer_session_ids":[]
  }
]`

func TestDecodeConversationArrayProcessesRecordsIncrementally(t *testing.T) {
	prefix := `[{"id":"first"},`
	input := prefix + `{"id":"second"}]`
	releaseReader := make(chan struct{})
	processedFirst := make(chan struct{})
	reader := &gatedConversationReader{data: []byte(input), gate: len(prefix), release: releaseReader}
	done := make(chan error, 1)
	go func() {
		done <- decodeConversationArray(reader, "test", func(index int, item struct {
			ID string `json:"id"`
		}) error {
			if index == 0 {
				close(processedFirst)
			}
			return nil
		})
	}()

	select {
	case <-processedFirst:
		close(releaseReader)
	case <-time.After(2 * time.Second):
		close(releaseReader)
		<-done
		t.Fatal("decoder did not process the first record before reading the second")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type gatedConversationReader struct {
	data     []byte
	gate     int
	pos      int
	release  <-chan struct{}
	released bool
}

func (r *gatedConversationReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !r.released && r.pos >= r.gate {
		<-r.release
		r.released = true
	}
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	limit := len(r.data)
	if r.pos < r.gate && limit > r.gate {
		limit = r.gate
	}
	if limit-r.pos > 1 {
		limit = r.pos + 1
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestLoadLoCoMoConversationFixtures(t *testing.T) {
	dataset, err := LoadLoCoMo(strings.NewReader(locomoFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Memories) != 2 || len(dataset.Queries) != 1 || len(dataset.Judgments) != 1 {
		t.Fatalf("unexpected adapted counts: memories=%d queries=%d judgments=%d", len(dataset.Memories), len(dataset.Queries), len(dataset.Judgments))
	}
	if dataset.Queries[0].Language != "en" || dataset.Queries[0].Wing != dataset.Memories[0].Wing || dataset.Queries[0].Room != "" {
		t.Fatalf("query language/wing not mapped: query=%+v memory=%+v", dataset.Queries[0], dataset.Memories[0])
	}
	if dataset.Memories[0].Room == dataset.Memories[1].Room {
		t.Fatal("LoCoMo turns need distinct rooms so exact duplicate turns are not collapsed during ingestion")
	}
	if dataset.Judgments[0].MemoryID != "fixture-1/D1:1" {
		t.Fatalf("evidence mapped to %q, want dialogue turn D1:1", dataset.Judgments[0].MemoryID)
	}
	if err := ValidateDataset(dataset); err != nil {
		t.Fatalf("adapted LoCoMo dataset is invalid: %v", err)
	}
}

func TestLoadLoCoMoIncludesSessionDateInMemoryContent(t *testing.T) {
	dataset, err := LoadLoCoMo(strings.NewReader(locomoFixture))
	if err != nil {
		t.Fatal(err)
	}
	want := "[1 January 2025] Alice: I prefer tea."
	if dataset.Memories[0].Content != want {
		t.Fatalf("memory content = %q, want %q", dataset.Memories[0].Content, want)
	}
}

func TestLoadLoCoMoWithoutMetadataKeepsPlainContent(t *testing.T) {
	fixture := `[
	  {
	    "sample_id":"plain-1",
	    "conversation":{
	      "session_1":[{"speaker":"Bob","dia_id":"D1:1","text":"We will meet."}]
	    },
	    "qa":[{"question":"What did Bob say?","answer":"PRIVATE_GOLD","evidence":["D1:1"],"category":4}]
	  }
	]`
	dataset, err := LoadLoCoMo(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if dataset.Memories[0].Content != "Bob: We will meet." {
		t.Fatalf("memory content = %q, want unchanged plain turn text", dataset.Memories[0].Content)
	}
}

func TestLoadLoCoMoIncludesImageCaption(t *testing.T) {
	fixture := `[
	  {
	    "sample_id":"image-1",
	    "conversation":{
	      "session_1_date_time":"2 February 2025",
	      "session_1":[
	        {"speaker":"Alice","dia_id":"D1:1","text":"Look at this.","blip_caption":"a dog in a park","query":"dog in park"}
	      ]
	    },
	    "qa":[{"question":"What is in the picture?","answer":"PRIVATE_GOLD","evidence":["D1:1"],"category":4}]
	  }
	]`
	dataset, err := LoadLoCoMo(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	content := dataset.Memories[0].Content
	if !strings.Contains(content, "image: a dog in a park") {
		t.Fatalf("memory content %q does not retain the BLIP caption", content)
	}
	if !strings.Contains(content, "image query: dog in park") {
		t.Fatalf("memory content %q does not retain the image query", content)
	}
}

func TestLoadLoCoMoExpandsCompoundEvidence(t *testing.T) {
	fixture := strings.Replace(locomoFixture, `"evidence":["D1:1"]`, `"evidence":["D1:1; D1:2"]`, 1)
	dataset, err := LoadLoCoMo(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Judgments) != 2 {
		t.Fatalf("judgments = %d, want one for each semicolon-separated evidence turn", len(dataset.Judgments))
	}
	want := map[string]bool{"fixture-1/D1:1": true, "fixture-1/D1:2": true}
	for _, judgment := range dataset.Judgments {
		delete(want, judgment.MemoryID)
	}
	if len(want) != 0 {
		t.Fatalf("missing evidence turns: %v", want)
	}
}

func TestLoadLongMemEvalFixtures(t *testing.T) {
	dataset, err := LoadLongMemEval(strings.NewReader(longMemEvalFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Memories) != 2 || len(dataset.Queries) != 1 || len(dataset.Judgments) != 1 {
		t.Fatalf("unexpected adapted counts: memories=%d queries=%d judgments=%d", len(dataset.Memories), len(dataset.Queries), len(dataset.Judgments))
	}
	if dataset.ExcludedQueries != 1 {
		t.Fatalf("excluded abstention count = %d, want 1", dataset.ExcludedQueries)
	}
	if dataset.Queries[0].Language != "en" || dataset.Queries[0].Wing != "longmemeval-fixture-q1" || dataset.Queries[0].Room != "" {
		t.Fatalf("query metadata not mapped: %+v", dataset.Queries[0])
	}
	if dataset.Judgments[0].MemoryID != "fixture-q1/s1" {
		t.Fatalf("evidence mapped to %q, want fixture-q1/s1", dataset.Judgments[0].MemoryID)
	}
	if err := ValidateDataset(dataset); err != nil {
		t.Fatalf("adapted LongMemEval dataset is invalid: %v", err)
	}
}

func TestLoadLongMemEvalDeduplicatesIdenticalSessions(t *testing.T) {
	fixture := `[{"question_id":"q1","question":"What was chosen?","haystack_session_ids":["s1","s1"],"haystack_sessions":[[{"role":"user","content":"I chose tea."}],[{"role":"user","content":"I chose tea."}]],"answer_session_ids":["s1"]}]`
	dataset, err := LoadLongMemEval(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Memories) != 1 || len(dataset.Queries) != 1 || len(dataset.Judgments) != 1 {
		t.Fatalf("duplicate session was not collapsed: memories=%d queries=%d judgments=%d", len(dataset.Memories), len(dataset.Queries), len(dataset.Judgments))
	}
	if dataset.Judgments[0].MemoryID != "q1/s1" {
		t.Fatalf("evidence maps to %q, want q1/s1", dataset.Judgments[0].MemoryID)
	}
}

func TestLoadLongMemEvalRejectsConflictingDuplicateSessions(t *testing.T) {
	fixture := `[{"question_id":"q1","question":"What was chosen?","haystack_session_ids":["s1","s1"],"haystack_sessions":[[{"role":"user","content":"I chose tea."}],[{"role":"user","content":"I chose coffee."}]],"answer_session_ids":["s1"]}]`
	if _, err := LoadLongMemEval(strings.NewReader(fixture)); err == nil || !strings.Contains(err.Error(), "conflicting duplicate session") {
		t.Fatalf("LoadLongMemEval() error = %v, want conflicting duplicate session error", err)
	}
}

func TestConversationLoadersUseStorageSafeIdentifiers(t *testing.T) {
	for name, load := range map[string]func() (Dataset, error){
		"locomo":      func() (Dataset, error) { return LoadLoCoMo(strings.NewReader(locomoFixture)) },
		"longmemeval": func() (Dataset, error) { return LoadLongMemEval(strings.NewReader(longMemEvalFixture)) },
	} {
		t.Run(name, func(t *testing.T) {
			dataset, err := load()
			if err != nil {
				t.Fatal(err)
			}
			check := func(label, value string) {
				t.Helper()
				if value == "" || len(value) > 100 || strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
					t.Errorf("%s %q is not safe for MIRA wing/room identifiers", label, value)
				}
			}
			for _, query := range dataset.Queries {
				check("query wing", query.Wing)
			}
			for _, memory := range dataset.Memories {
				check("memory wing", memory.Wing)
				check("memory room", memory.Room)
			}
		})
	}
}

func TestConversationLoaderKeepsGoldOutOfMemories(t *testing.T) {
	for name, load := range map[string]func() (Dataset, error){
		"locomo":      func() (Dataset, error) { return LoadLoCoMo(strings.NewReader(locomoFixture)) },
		"longmemeval": func() (Dataset, error) { return LoadLongMemEval(strings.NewReader(longMemEvalFixture)) },
	} {
		t.Run(name, func(t *testing.T) {
			dataset, err := load()
			if err != nil {
				t.Fatal(err)
			}
			for _, memory := range dataset.Memories {
				if strings.Contains(memory.Content, "PRIVATE_GOLD") || strings.Contains(memory.Content, "PRIVATE_ABSTENTION_GOLD") {
					t.Fatalf("gold answer leaked into indexed memory %q", memory.ID)
				}
			}
		})
	}
}

func TestConversationLoaderExcludesLoCoMoQueriesWithUnknownEvidence(t *testing.T) {
	badLoCoMo := strings.Replace(locomoFixture, `"D1:1"`, `"D99:99"`, 1)
	badLoCoMo = strings.Replace(badLoCoMo, `"qa":[`, `"qa":[{"question":"valid query","evidence":["D1:2"]},`, 1)
	dataset, err := LoadLoCoMo(strings.NewReader(badLoCoMo))
	if err != nil {
		t.Fatalf("LoadLoCoMo() error = %v, want invalid-evidence query to be counted as excluded", err)
	}
	if dataset.ExcludedQueries != 1 || len(dataset.Queries) != 1 || len(dataset.Judgments) != 1 || dataset.Judgments[0].MemoryID != "fixture-1/D1:2" {
		t.Fatalf("invalid-evidence query was not fully excluded: excluded=%d queries=%d judgments=%d", dataset.ExcludedQueries, len(dataset.Queries), len(dataset.Judgments))
	}

	badLongMemEval := strings.Replace(longMemEvalFixture, `"answer_session_ids":["s1"]`, `"answer_session_ids":["missing"]`, 1)
	if _, err := LoadLongMemEval(strings.NewReader(badLongMemEval)); err == nil || !strings.Contains(err.Error(), "unknown evidence") {
		t.Fatalf("LoadLongMemEval() error = %v, want unknown evidence", err)
	}
}

func TestLoadConversationFileRequiresLocalPathAndRecordsChecksum(t *testing.T) {
	if _, err := LoadConversationFile("locomo", "", "rev-1", "CC-BY-NC-4.0"); err == nil {
		t.Fatal("LoadConversationFile() accepted an empty path")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "locomo.json")
	if err := os.WriteFile(path, []byte(locomoFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	dataset, err := LoadConversationFile("locomo", path, "rev-1", "CC-BY-NC-4.0")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(locomoFixture))
	if dataset.Version != "rev-1" || dataset.Provenance == nil || dataset.Provenance.Revision != "rev-1" || dataset.Provenance.License != "CC-BY-NC-4.0" || dataset.Provenance.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("source provenance missing or incorrect: %+v", dataset.Provenance)
	}
}

func TestTargetedDatasetSeparatesFrenchEnglishAndCode(t *testing.T) {
	file, err := os.Open(filepath.Join("..", "..", "benchmarks", "datasets", "mira-targeted-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dataset, err := LoadDataset(file)
	if err != nil {
		t.Fatal(err)
	}
	languages := make(map[string]bool)
	for _, query := range dataset.Queries {
		languages[query.Language] = true
	}
	for _, language := range []string{"fr", "en", "mixed", "code"} {
		if !languages[language] {
			t.Errorf("targeted dataset missing language %q", language)
		}
	}
	if dataset.Provenance == nil || !dataset.Provenance.InternalDiagnostic {
		t.Fatal("targeted dataset must be marked as an internal diagnostic")
	}
}
