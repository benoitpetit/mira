package agentmemory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/google/uuid"
)

func TestCaptureLearnsOnlyFromAssistantMessagesAndStoresBoundedEvidence(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.Capture(context.Background(), CaptureRequest{
		AgentID: "agent",
		Messages: []ConversationObservation{
			{Role: "user", Content: "I am very humorous and direct."},
			{Role: "assistant", Content: "I will analyze this carefully and explain it step by step."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, trait := range snapshot.PersonalityTraits {
		if trait.Name == "humorous" {
			t.Fatalf("user-only trait was learned: %+v", trait)
		}
	}
	if len(snapshot.Evidence) == 0 || snapshot.Evidence[0].Role != "assistant" {
		t.Fatalf("assistant evidence was not retained: %+v", snapshot.Evidence)
	}
	if len(snapshot.Evidence[0].Excerpt) > maxTraitEvidenceExcerpt {
		t.Fatalf("evidence excerpt is not bounded: %d", len(snapshot.Evidence[0].Excerpt))
	}
}

func TestCaptureIsAtomicWhenEvidencePersistenceFails(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.db.Exec(`CREATE TRIGGER reject_trait_evidence BEFORE INSERT ON agent_memory_trait_evidence BEGIN SELECT RAISE(ABORT, 'evidence rejected'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Capture(context.Background(), CaptureRequest{AgentID: "atomic", AgentResponses: []string{"I analyze carefully and explain clearly."}})
	if err == nil {
		t.Fatal("expected evidence persistence failure")
	}
	var count int
	if err := runtime.db.QueryRow(`SELECT COUNT(*) FROM agent_memory_identities WHERE agent_id=?`, "atomic").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("snapshot survived failed evidence transaction: %d rows", count)
	}
}

func TestCapturePreservesPreviousModelWhenOmitted(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "model", ModelID: "model-a", AgentResponses: []string{"I answer precisely."}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "model", AgentResponses: []string{"I answer carefully."}})
	if err != nil {
		t.Fatal(err)
	}
	if second.ModelIdentifier != first.ModelIdentifier {
		t.Fatalf("omitted model identifier became %q, want %q", second.ModelIdentifier, first.ModelIdentifier)
	}
}

func TestCompactHistoryRetainsMilestonesAndMarksIntermediates(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxHistoryVersions = 2
	cfg.MaxMilestoneVersions = 1
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "retained", AgentResponses: []string{fmt.Sprintf("I analyze iteration %d.", i)}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := runtime.Update(context.Background(), "retained", "be more technical", "explicit milestone"); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.CompactHistory(context.Background(), "retained"); err != nil {
		t.Fatal(err)
	}
	var compacted int
	if err := runtime.db.QueryRow(`SELECT COUNT(*) FROM agent_memory_identities WHERE agent_id=? AND retention_class='compacted'`, "retained").Scan(&compacted); err != nil {
		t.Fatal(err)
	}
	if compacted == 0 {
		t.Fatal("expected intermediate snapshots to be compacted")
	}
	history, err := runtime.History(context.Background(), "retained", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) < 2 || history[0].RetentionClass == "compacted" {
		t.Fatalf("current snapshot was not retained: %+v", history)
	}
	for _, snap := range history {
		if snap.ChangeReason == "explicit milestone" && snap.RetentionClass == "compacted" {
			t.Fatal("explicit milestone was compacted")
		}
	}
}

func TestCompactHistoryBoundsMilestones(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxHistoryVersions = 2
	cfg.MaxMilestoneVersions = 1
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "milestones", ModelID: "model-a", AgentResponses: []string{"I answer clearly."}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, _, err := runtime.Update(context.Background(), "milestones", "be more technical", fmt.Sprintf("milestone-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runtime.CompactHistory(context.Background(), "milestones"); err != nil {
		t.Fatal(err)
	}
	var retained int
	if err := runtime.db.QueryRow(`SELECT COUNT(*) FROM agent_memory_identities WHERE agent_id=? AND COALESCE(retention_class, 'current') <> 'compacted'`, "milestones").Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained > cfg.MaxHistoryVersions+cfg.MaxMilestoneVersions {
		t.Fatalf("retained snapshots = %d, want <= %d", retained, cfg.MaxHistoryVersions+cfg.MaxMilestoneVersions)
	}
}

func TestConversationObservationJSONRoundTripNormalizesUnknownRole(t *testing.T) {
	encoded, err := json.Marshal(ConversationObservation{Role: "alien", Content: "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded ConversationObservation
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Role != "unattributed" {
		t.Fatalf("unknown role was not normalized: %q", decoded.Role)
	}
}

type testMemoryProvider struct {
	requestedBudget int
}

func (p *testMemoryProvider) GetMiraMemories(_ context.Context, _ string, _ string, budget, _ int) ([]MemoryReference, error) {
	p.requestedBudget = budget
	return []MemoryReference{{MemoryID: uuid.New(), Content: "A memory evidence sentence."}}, nil
}
func (p *testMemoryProvider) LinkIdentityToMemory(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}
func (p *testMemoryProvider) NotifyMiraOfIdentityChange(context.Context, string, string) error {
	return nil
}

func TestExtractTraitsCountsObservationsAndUnderstandsNegation(t *testing.T) {
	traits := extractTraits("I do not analyze this problem and I am not humorous.", DefaultConfig())
	for _, trait := range traits {
		if trait.Name == "analytical" || trait.Name == "humorous" {
			t.Fatalf("negated trait was extracted: %+v", trait)
		}
	}

	traits = extractTraits("I analyze the problem, analyze the evidence, and analyze the result.", DefaultConfig())
	for _, trait := range traits {
		if trait.Name == "analytical" && trait.EvidenceCount != 1 {
			t.Fatalf("evidence count should represent one observation, got %d", trait.EvidenceCount)
		}
	}
}

func TestExtractVoicePreservesObservedBooleansAcrossCaptures(t *testing.T) {
	voice := neutralSnapshot("agent", "model", time.Now()).VoiceProfile
	voice = extractVoice("Great work 😀", voice)
	if !voice.UsesEmojis {
		t.Fatal("expected emoji observation")
	}
	voice = extractVoice("A plain answer.", voice)
	if !voice.UsesEmojis {
		t.Fatal("a later capture without emojis erased the observed preference")
	}
}

func TestUpdateSupportsNegativeDirectiveAndPersistsReason(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", AgentResponses: []string{"Please answer formally."}})
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := runtime.Update(context.Background(), "agent", "be less formal", "user preference")
	if err != nil {
		t.Fatal(err)
	}
	if next.VoiceProfile.FormalityLevel >= first.VoiceProfile.FormalityLevel {
		t.Fatalf("negative directive did not lower formality: %.2f -> %.2f", first.VoiceProfile.FormalityLevel, next.VoiceProfile.FormalityLevel)
	}
	if next.ChangeReason != "user preference" {
		t.Fatalf("change reason was not persisted: %q", next.ChangeReason)
	}
}

func TestPatchRejectsUnknownKeysAndWrongTypes(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runtime.Patch(context.Background(), "agent", map[string]interface{}{"unknown": 0.5}, "test"); err == nil {
		t.Fatal("expected unknown patch field to be rejected")
	}
	if _, _, err := runtime.Patch(context.Background(), "agent", map[string]interface{}{"uses_emojis": "yes"}, "test"); err == nil {
		t.Fatal("expected wrong patch type to be rejected")
	}
}

func TestRecallAllocatesRemainingBudgetToDelimitedMemoryEvidence(t *testing.T) {
	provider := &testMemoryProvider{}
	cfg := DefaultConfig()
	cfg.EnrichWithMiraMemories = true
	runtime, err := NewRuntime(testDB(t), cfg, provider)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", AgentResponses: []string{"I prefer clear answers."}}); err != nil {
		t.Fatal(err)
	}
	prompt, err := runtime.Recall(context.Background(), "agent", "current context", 300)
	if err != nil {
		t.Fatal(err)
	}
	if provider.requestedBudget <= 0 || !strings.Contains(prompt.Content, "non-normative") || !strings.Contains(prompt.Content, "A memory evidence sentence.") {
		t.Fatalf("memory evidence was not allocated/delimited: budget=%d prompt=%q", provider.requestedBudget, prompt.Content)
	}
	if provider.requestedBudget > 120 {
		t.Fatalf("evidence budget=%d exceeds the 40%% partition of a 300-token budget", provider.requestedBudget)
	}
}

func TestControllerAcceptsObjectBehavioralMetrics(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	controller := NewController(runtime)
	for _, tool := range controller.ToolDefinitions() {
		if tool.Name == ToolPrefix+"capture" {
			property, ok := tool.InputSchema.Properties["behavioral_metrics"].(map[string]interface{})
			if !ok || property["type"] != "object" {
				t.Fatalf("behavioral_metrics schema is not an object: %#v", tool.InputSchema.Properties["behavioral_metrics"])
			}
		}
	}
	if _, err := controller.Call(context.Background(), ToolPrefix+"capture", map[string]interface{}{
		"agent_id": "agent", "conversation": "clear answer", "behavioral_metrics": map[string]interface{}{"success_rate": .9},
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.Latest(context.Background(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.BehavioralMetrics["success_rate"] != .9 {
		t.Fatalf("object behavioral metrics were not persisted: %#v", snapshot.BehavioralMetrics)
	}
}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	repo, err := storage.NewSQLiteRepository(filepath.Join(t.TempDir(), "mira.db"), storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo.DB()
}

func TestCaptureUsesConversationWhenAgentResponsesAreAbsent(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", Conversation: "I prefer concise and direct answers. Please be transparent."})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Version != 1 || len(snapshot.PersonalityTraits) != 0 {
		t.Fatalf("unattributed conversation unexpectedly changed identity: version=%d traits=%d", snapshot.Version, len(snapshot.PersonalityTraits))
	}
}

func TestCapturePersistsSessionIDAndRecallWaitsForStableTraits(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MinObservationsForTrait = 2
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", SessionID: "session-a", AgentResponses: []string{"Please be transparent and direct."}})
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionID != "session-a" {
		t.Fatalf("session id was not persisted: %q", first.SessionID)
	}
	prompt, err := runtime.Recall(context.Background(), "agent", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt.Content, "transparent (confidence") {
		t.Fatal("a single observation was exposed as a stable trait")
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", SessionID: "session-b", AgentResponses: []string{"Please be transparent and direct."}}); err != nil {
		t.Fatal(err)
	}
	second, err := runtime.Latest(context.Background(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID != "session-b" {
		t.Fatalf("latest session id was not updated: %q", second.SessionID)
	}
	prompt, err = runtime.Recall(context.Background(), "agent", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.Content, "transparent (confidence") {
		t.Fatal("repeated observation was not exposed as stable trait")
	}
}

func TestRecallNeverExceedsConfiguredBudget(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxBudgetTokens = 120
	cfg.DefaultBudgetTokens = 80
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", AgentResponses: []string{"I prefer clear, direct, technical answers with a structured explanation and careful uncertainty."}})
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := runtime.Recall(context.Background(), "agent", "", 10000)
	if err != nil {
		t.Fatal(err)
	}
	if prompt.BudgetTokens != 120 || prompt.TokenEstimate > 120 {
		t.Fatalf("budget mismatch: %+v", prompt)
	}
}

func TestPatchKeepsSnapshotsImmutable(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", AgentResponses: []string{"I prefer clear answers."}})
	if err != nil {
		t.Fatal(err)
	}
	second, result, err := runtime.Patch(context.Background(), "agent", map[string]interface{}{"enthusiasm_level": 0.9}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if result.NewVersion != 2 || second.DerivedFromID == nil || *second.DerivedFromID != first.ID {
		t.Fatalf("invalid immutable lineage: %+v", result)
	}
	history, err := runtime.History(context.Background(), "agent", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[1].ID != first.ID || history[1].VoiceProfile.EnthusiasmLevel == second.VoiceProfile.EnthusiasmLevel {
		t.Fatal("previous snapshot was modified")
	}
}

func TestUpdatesAndPatchesStartAtVersionOne(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	updated, result, err := runtime.Update(context.Background(), "new-agent", "be more concise", "test")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 1 || result.NewVersion != 1 || updated.DerivedFromID != nil {
		t.Fatalf("new identity update has invalid lineage: snapshot=%+v result=%+v", updated, result)
	}
	history, err := runtime.History(context.Background(), "new-agent", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("expected one initial snapshot, got %d", len(history))
	}
}

func TestModelSwapCreatesInternalizedIdentitySnapshot(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", ModelID: "model-a", AgentResponses: []string{"I prefer clear answers."}})
	if err != nil {
		t.Fatal(err)
	}
	swap, prompt, err := runtime.HandleSwap(context.Background(), "agent", "model-a", "model-b")
	if err != nil {
		t.Fatal(err)
	}
	if !swap.ReinforcementApplied || prompt.SnapshotVersion != 2 {
		t.Fatalf("model swap did not reinforce identity: swap=%+v prompt=%+v", swap, prompt)
	}
	latest, err := runtime.Latest(context.Background(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	if latest.ModelIdentifier != "model-b" || latest.DerivedFromID == nil || *latest.DerivedFromID != first.ID {
		t.Fatalf("model swap lost snapshot lineage: %+v", latest)
	}
}

func TestModelSwapHonorsAutoReinforceAndModelLineage(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoReinforce = false
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", ModelID: "model-a", AgentResponses: []string{"I prefer clear answers."}}); err != nil {
		t.Fatal(err)
	}
	swap, prompt, err := runtime.HandleSwap(context.Background(), "agent", "model-a", "model-b")
	if err != nil {
		t.Fatal(err)
	}
	if swap.ReinforcementApplied || prompt != nil {
		t.Fatalf("reinforcement was applied while disabled: swap=%+v prompt=%+v", swap, prompt)
	}
	latest, err := runtime.Latest(context.Background(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	if latest.ModelIdentifier != "model-a" || latest.Version != 1 {
		t.Fatalf("disabled reinforcement changed identity: %+v", latest)
	}
	if _, _, err := runtime.HandleSwap(context.Background(), "agent", "wrong-model", "model-c"); err == nil {
		t.Fatal("model transition accepted a stale from_model")
	}
}

func TestEvolutionDisabledRejectsNewVersionsButRecordsSwap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EvolutionEnabled = false
	runtime, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", ModelID: "model-a", AgentResponses: []string{"I prefer clear answers."}}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "agent", ModelID: "model-a", AgentResponses: []string{"I prefer direct answers."}}); err == nil {
		t.Fatal("capture created a version while evolution was disabled")
	}
	if _, _, err := runtime.Update(context.Background(), "agent", "be concise", "test"); err == nil {
		t.Fatal("update created a version while evolution was disabled")
	}
	swap, prompt, err := runtime.HandleSwap(context.Background(), "agent", "model-a", "model-b")
	if err != nil {
		t.Fatal(err)
	}
	if !swap.IdentityPreserved || swap.ReinforcementApplied || prompt != nil {
		t.Fatalf("disabled evolution produced reinforcement: swap=%+v prompt=%+v", swap, prompt)
	}
}

func TestAgentMemoryUsesSharedEncryptedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "encrypted-mira.db")
	key := "mira-agent-memory-test-key"
	repo, err := storage.NewSQLiteRepository(path, storage.SQLiteOptions{EncryptionKey: key})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := NewRuntime(repo.DB(), DefaultConfig(), nil)
	if err != nil {
		_ = repo.Close()
		t.Fatal(err)
	}
	if _, err := runtime.Capture(context.Background(), CaptureRequest{AgentID: "encrypted-agent", AgentResponses: []string{"I prefer precise answers."}}); err != nil {
		_ = repo.Close()
		t.Fatal(err)
	}
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := storage.NewSQLiteRepository(path, storage.SQLiteOptions{EncryptionKey: key})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopenedRuntime, err := NewRuntime(reopened.DB(), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := reopenedRuntime.Latest(context.Background(), "encrypted-agent")
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.AgentID != "encrypted-agent" {
		t.Fatalf("identity was not recovered from encrypted shared database: %+v", latest)
	}
}

func TestControllerUsesSoulNamesAndRejectsBareNames(t *testing.T) {
	runtime, err := NewRuntime(testDB(t), DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range NewController(runtime).ToolDefinitions() {
		if len(tool.Name) < len(ToolPrefix) || tool.Name[:len(ToolPrefix)] != ToolPrefix {
			t.Fatalf("unexpected public tool %q", tool.Name)
		}
	}
	if _, err := NewController(runtime).Call(context.Background(), "capture", map[string]interface{}{}); err == nil || !strings.Contains(err.Error(), "unknown soul tool") {
		t.Fatalf("bare tool name was accepted: %v", err)
	}
}

func TestCompactHistorySkipsAlreadyCompactedSnapshots(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxHistoryVersions = 2
	cfg.MaxMilestoneVersions = 1
	r, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if _, err := r.Capture(ctx, CaptureRequest{AgentID: "skip", AgentResponses: []string{"I explain carefully."}}); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	if err := r.db.QueryRow(`SELECT id FROM agent_memory_identities WHERE agent_id=? AND retention_class='compacted' LIMIT 1`, "skip").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec(`UPDATE agent_memory_identities SET snapshot_json='not json' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := r.Capture(ctx, CaptureRequest{AgentID: "skip", AgentResponses: []string{"I explain carefully."}}); err != nil {
			t.Fatalf("capture re-read compacted snapshot: %v", err)
		}
		var retained int
		if err := r.db.QueryRow(`SELECT COUNT(*) FROM agent_memory_identities WHERE agent_id=? AND COALESCE(retention_class, 'current') <> 'compacted'`, "skip").Scan(&retained); err != nil {
			t.Fatal(err)
		}
		if retained > cfg.MaxHistoryVersions+cfg.MaxMilestoneVersions+1 {
			t.Fatalf("unbounded compaction input: %d", retained)
		}
	}
}

func TestCompactHistoryRetainsLineageAndHistoryAfterRepeatedCaptures(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxHistoryVersions = 2
	cfg.MaxMilestoneVersions = 1
	r, err := NewRuntime(testDB(t), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const agent = "lineage"
	var snapshots []*Snapshot
	capture := func() {
		t.Helper()
		s, err := r.Capture(ctx, CaptureRequest{AgentID: agent, AgentResponses: []string{"I explain carefully."}})
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, s)
	}
	milestone := func(reason string) {
		t.Helper()
		s, _, err := r.Update(ctx, agent, "be more technical", reason)
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, s)
	}
	capture()
	milestone("old milestone")
	capture()
	milestone("latest milestone")
	for i := 0; i < 4; i++ {
		capture()
		if _, err := r.CompactHistory(ctx, agent); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.db.Query(`SELECT snapshot_json FROM agent_memory_identities WHERE agent_id=? AND COALESCE(retention_class, 'current') <> 'compacted' ORDER BY version DESC`, agent)
	if err != nil {
		t.Fatal(err)
	}
	var retained []int
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			t.Fatal(err)
		}
		s, err := decodeSnapshot(payload)
		if err != nil {
			t.Fatal(err)
		}
		retained = append(retained, s.Version)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if fmt.Sprint(retained) != "[8 7 4 1]" {
		t.Fatalf("retained versions = %v, want [8 7 4 1]", retained)
	}
	history, err := r.History(ctx, agent, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].ID != snapshots[7].ID || history[1].ID != snapshots[6].ID {
		t.Fatalf("public history = %+v", history)
	}
	for i, snap := range snapshots {
		var payload string
		if err := r.db.QueryRow(`SELECT snapshot_json FROM agent_memory_identities WHERE id=?`, snap.ID.String()).Scan(&payload); err != nil {
			t.Fatalf("version %d missing: %v", i+1, err)
		}
		stored, err := decodeSnapshot(payload)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if stored.DerivedFromID != nil {
				t.Fatal("first snapshot has a parent")
			}
			continue
		}
		if stored.DerivedFromID == nil || *stored.DerivedFromID != snapshots[i-1].ID {
			t.Fatalf("version %d has wrong parent", i+1)
		}
		var parent string
		if err := r.db.QueryRow(`SELECT snapshot_json FROM agent_memory_identities WHERE id=?`, stored.DerivedFromID.String()).Scan(&parent); err != nil {
			t.Fatalf("version %d parent missing: %v", i+1, err)
		}
		if _, err := decodeSnapshot(parent); err != nil {
			t.Fatalf("version %d parent unreadable: %v", i+1, err)
		}
	}
	// Raising the limit exposes retained snapshots, not previously compacted ones.
	r.cfg.MaxHistoryVersions = 20
	if _, err := r.CompactHistory(ctx, agent); err != nil {
		t.Fatal(err)
	}
	history, err = r.History(ctx, agent, 100)
	if err != nil {
		t.Fatal(err)
	}
	var versions []int
	for _, s := range history {
		versions = append(versions, s.Version)
	}
	if fmt.Sprint(versions) != "[8 7 4 1]" {
		t.Fatalf("history after raising limit = %v", versions)
	}
}
