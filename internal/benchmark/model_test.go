package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyEmbeddingModel(t *testing.T) {
	dir := t.TempDir()
	data := []byte("model fixture")
	if err := os.WriteFile(filepath.Join(dir, "spago_model.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	lock := EmbeddingModelLock{ModelID: DefaultEmbeddingModelID, Dimension: DefaultEmbeddingDimension, Revision: "c21050a7ef692090620a6d037dd736908f9c7cf6", License: "Apache-2.0", Upstream: "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2", Files: []ModelArtifact{{Path: "spago_model.bin", SHA256: hex.EncodeToString(sum[:])}}}
	if err := VerifyEmbeddingModel(dir, lock); err != nil {
		t.Fatalf("valid model rejected: %v", err)
	}
	multilingual := lock
	multilingual.ModelID = "intfloat/multilingual-e5-small"
	if err := VerifyEmbeddingModel(dir, multilingual); err != nil {
		t.Fatalf("valid pinned multilingual model id rejected: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*EmbeddingModelLock)
	}{
		{"unsafe model", func(l *EmbeddingModelLock) { l.ModelID = "../outside" }},
		{"mutable revision", func(l *EmbeddingModelLock) { l.Revision = "main" }},
		{"changed checksum", func(l *EmbeddingModelLock) {
			l.Files[0].SHA256 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}},
		{"unsafe artifact path", func(l *EmbeddingModelLock) { l.Files[0].Path = "../secret" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bad := lock
			bad.Files = append([]ModelArtifact(nil), lock.Files...)
			tt.mutate(&bad)
			if err := VerifyEmbeddingModel(dir, bad); err == nil {
				t.Fatal("invalid model lock accepted")
			}
		})
	}
}

func TestPrepareEvaluationModelCopiesMultilingualArtifactsIntoWorkspace(t *testing.T) {
	root, source := t.TempDir(), t.TempDir()
	artifact := []byte("immutable source model file")
	if err := os.WriteFile(filepath.Join(source, "config.json"), artifact, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifact)
	lock := EmbeddingModelLock{ModelID: "intfloat/multilingual-e5-small", Dimension: 384, Revision: strings.Repeat("a", 40), License: "MIT", Upstream: "https://huggingface.co/intfloat/multilingual-e5-small", Files: []ModelArtifact{{Path: "config.json", SHA256: hex.EncodeToString(sum[:])}}}
	prepared, err := PrepareEvaluationModel(root, source, lock)
	if err != nil {
		t.Fatal(err)
	}
	if prepared == source || !strings.HasPrefix(prepared, root) {
		t.Fatalf("prepared model path = %q, want an isolated workspace path below %q", prepared, root)
	}
	got, err := os.ReadFile(filepath.Join(prepared, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, artifact) {
		t.Fatal("prepared artifact contents differ from the pinned source file")
	}
	if _, err := os.Stat(filepath.Join(source, "spiece.model")); !os.IsNotExist(err) {
		t.Fatal("preparing evaluation model modified the source directory")
	}
}

func TestPrepareEvaluationModelLeavesDefaultModelInPlace(t *testing.T) {
	root, source := t.TempDir(), t.TempDir()
	artifact := []byte("default model artifact")
	if err := os.WriteFile(filepath.Join(source, "model.bin"), artifact, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifact)
	lock := EmbeddingModelLock{ModelID: DefaultEmbeddingModelID, Dimension: 384, Revision: strings.Repeat("a", 40), License: "Apache-2.0", Upstream: "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2", Files: []ModelArtifact{{Path: "model.bin", SHA256: hex.EncodeToString(sum[:])}}}
	prepared, err := PrepareEvaluationModel(root, source, lock)
	if err != nil {
		t.Fatal(err)
	}
	if prepared != source {
		t.Fatalf("default model path = %q, want unchanged source %q", prepared, source)
	}
}
