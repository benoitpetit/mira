package main

import (
	"context"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
)

type gcArchiveFake struct {
	previewCalls int
	executeCalls int
}

func (f *gcArchiveFake) Execute(context.Context) (*interactors.ArchiveMemoriesOutput, error) {
	f.executeCalls++
	return &interactors.ArchiveMemoriesOutput{Result: &valueobjects.ArchiveResult{SessionNotes: 2}}, nil
}

func (f *gcArchiveFake) Preview(context.Context) (*interactors.ArchiveMemoriesOutput, error) {
	f.previewCalls++
	return &interactors.ArchiveMemoriesOutput{Result: &valueobjects.ArchiveResult{SessionNotes: 2}}, nil
}

func TestGCRequiresApplyToArchive(t *testing.T) {
	command := newGCCmd()
	apply, err := command.Flags().GetBool("apply")
	if err != nil {
		t.Fatal(err)
	}
	if apply {
		t.Fatal("--apply is enabled by default")
	}
	fake := &gcArchiveFake{}
	if _, err := executeGC(context.Background(), fake, false); err != nil {
		t.Fatal(err)
	}
	if fake.previewCalls != 1 || fake.executeCalls != 0 {
		t.Fatalf("preview calls=%d archive calls=%d, want preview only", fake.previewCalls, fake.executeCalls)
	}
}

func TestGCDryRunDoesNotChangeMemoryState(t *testing.T) {
	fake := &gcArchiveFake{}
	if _, err := executeGC(context.Background(), fake, false); err != nil {
		t.Fatal(err)
	}
	if fake.executeCalls != 0 {
		t.Fatalf("dry-run executed archive %d times", fake.executeCalls)
	}
}
