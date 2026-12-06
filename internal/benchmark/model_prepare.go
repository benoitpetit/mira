package benchmark

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PrepareEvaluationModel keeps models that need local conversion artifacts
// isolated from the user's pinned source directory.
func PrepareEvaluationModel(workspace, source string, lock EmbeddingModelLock) (string, error) {
	if err := VerifyEmbeddingModel(source, lock); err != nil {
		return "", err
	}
	if !strings.Contains(strings.ToLower(lock.ModelID), "multilingual-e5-") {
		return source, nil
	}
	destination := filepath.Join(workspace, "prepared-models", filepath.FromSlash(lock.ModelID))
	for _, artifact := range lock.Files {
		from := filepath.Join(source, artifact.Path)
		to := filepath.Join(destination, artifact.Path)
		if err := copyPinnedArtifact(from, to); err != nil {
			return "", fmt.Errorf("prepare pinned model artifact %q: %w", artifact.Path, err)
		}
	}
	return destination, nil
}

func copyPinnedArtifact(source, target string) error {
	//nolint:gosec // G703: source is built from a verified model directory and a validated lock-relative path.
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	temporary, err := os.CreateTemp(filepath.Dir(target), "artifact-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	if _, err := io.Copy(temporary, input); err != nil {
		_ = temporary.Close()
		//nolint:gosec // G703: temporaryPath is returned by os.CreateTemp in the target directory.
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := temporary.Close(); err != nil {
		//nolint:gosec // G703: temporaryPath is returned by os.CreateTemp in the target directory.
		_ = os.Remove(temporaryPath)
		return err
	}
	//nolint:gosec // G703: target is derived from the verified workspace and validated model lock paths.
	if err := os.Rename(temporaryPath, target); err != nil {
		//nolint:gosec // G703: temporaryPath is returned by os.CreateTemp in the target directory.
		_ = os.Remove(temporaryPath)
		return err
	}
	return nil
}

// linkOrCopyModelTree avoids directory symlinks so local Windows runs do not
// require Developer Mode or a special symlink privilege. Hard links keep
// repeated benchmark applications cheap on the same volume; copies are the
// portable fallback for cross-volume or unsupported filesystems.
func linkOrCopyModelTree(source, target string) error {
	//nolint:gosec // G703: target is a caller-selected private workspace directory.
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("model tree contains unsupported symbolic link %q", relative)
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			//nolint:gosec // G703: relative is obtained from WalkDir under source and cannot escape target.
			return os.MkdirAll(destination, 0o700)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("model tree contains unsupported file type %q", relative)
		}
		//nolint:gosec // G703: destination is contained under target using a WalkDir-relative path.
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		//nolint:gosec // G122: WalkDir rejects symlinks before linking; source is a verified, pinned model tree.
		if err := os.Link(path, destination); err == nil {
			return nil
		}
		return copyPinnedArtifact(path, destination)
	})
}
