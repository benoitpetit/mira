package extraction

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/nlpodyssey/spago/embeddings/store/diskstore"
)

func openEmbeddingRepository(repoPath string) (*diskstore.Repository, string, error) {
	if runtime.GOOS != "windows" {
		repo, err := diskstore.NewRepository(repoPath, diskstore.ReadOnlyMode)
		return repo, "", err
	}

	tempDir, err := os.MkdirTemp("", "mira-embedding-repo-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temporary embedding repository: %w", err)
	}
	copiedRepoPath := filepath.Join(tempDir, "repo")
	if err := copyEmbeddingDirectory(repoPath, copiedRepoPath); err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, "", fmt.Errorf("copy embedding repository for Windows: %w", err)
	}
	repo, err := diskstore.NewRepository(copiedRepoPath, diskstore.ReadWriteMode)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, "", err
	}
	return repo, tempDir, nil
}

func copyEmbeddingDirectory(source, destination string) error {
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return err
	}
	sourceRoot, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	walkErr := filepath.WalkDir(source, func(sourcePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relativePath, err := filepath.Rel(source, sourcePath)
		if err != nil {
			return err
		}
		destinationPath := filepath.Join(destination, relativePath)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(destinationPath, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported embedding repository entry %q", sourcePath)
		}

		input, err := sourceRoot.Open(relativePath)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(destinationPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputErr := input.Close()
		outputErr := output.Close()
		return errors.Join(copyErr, inputErr, outputErr)
	})
	return errors.Join(walkErr, sourceRoot.Close())
}

func closeEmbeddingRepository(repo *diskstore.Repository, tempDir string) error {
	var closeErr error
	if repo != nil {
		closeErr = repo.Close()
	}
	if tempDir != "" {
		closeErr = errors.Join(closeErr, os.RemoveAll(tempDir))
	}
	return closeErr
}
