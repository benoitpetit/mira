package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/daemon"
	"github.com/spf13/cobra"
)

// updateAssetNames mirrors scripts/install.sh and scripts/install.ps1: tar.gz
// archives for Linux and macOS, an .exe.zip for Windows, with SHA256SUMS beside
// every asset.
func assetForPlatform(goos, goarch string) (string, error) {
	switch goos {
	case "linux", "darwin":
		switch goarch {
		case "amd64", "arm64":
			return fmt.Sprintf("mira-%s-%s.tar.gz", goos, goarch), nil
		}
	case "windows":
		switch goarch {
		case "amd64", "arm64":
			return fmt.Sprintf("mira-windows-%s.exe.zip", goarch), nil
		}
	}
	return "", fmt.Errorf("unsupported platform %s/%s (supported: linux, darwin and windows on amd64/arm64)", goos, goarch)
}

// compareVersions orders dotted numeric versions such as 0.9.1. Missing
// segments count as zero, so 0.9 equals 0.9.0. Non-numeric segments compare as
// zero, which keeps malformed tags from crashing the update flow.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		av, bv := segmentVersion(as, i), segmentVersion(bs, i)
		switch {
		case av < bv:
			return -1
		case av > bv:
			return 1
		}
	}
	return 0
}

func segmentVersion(segments []string, index int) int {
	if index >= len(segments) {
		return 0
	}
	value, err := strconv.Atoi(strings.TrimSpace(segments[index]))
	if err != nil {
		return 0
	}
	return value
}

// parseChecksums reads a SHA256SUMS file of "<hex>  <asset>" lines.
func parseChecksums(data []byte) map[string]string {
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sums[strings.TrimPrefix(fields[1], "*")] = strings.ToLower(fields[0])
	}
	return sums
}

// verifyChecksum compares the SHA-256 of the downloaded payload with the hash
// published in SHA256SUMS. Any mismatch is fatal before a single byte is
// written near the installed binary.
func verifyChecksum(asset string, payload []byte, sums map[string]string) error {
	expected, ok := sums[asset]
	if !ok {
		return fmt.Errorf("SHA256SUMS does not contain %s", asset)
	}
	if expected != sha256Hex(payload) {
		return fmt.Errorf("checksum verification failed for %s", asset)
	}
	return nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// extractBinary returns the mira executable stored in a release archive. Unix
// archives use tar.gz with a plain "mira" member or a platform-suffixed name;
// Windows archives are zip files containing "mira-windows-<arch>.exe".
func extractBinary(archive []byte, goos, goarch string) ([]byte, error) {
	switch goos {
	case "linux", "darwin":
		return extractTarGzBinary(archive, goos, goarch)
	case "windows":
		return extractZipBinary(archive, goarch)
	}
	return nil, fmt.Errorf("unsupported platform %s", goos)
}

func extractTarGzBinary(archive []byte, goos, goarch string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open release archive: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	platformFallback := []byte(nil)
	foundFallback := false
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read release archive: %w", err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(header.Name, "./")
		switch name {
		case "mira":
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("read mira binary: %w", err)
			}
			return data, nil
		case fmt.Sprintf("mira-%s-%s", goos, goarch):
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("read mira binary: %w", err)
			}
			platformFallback, foundFallback = data, true
		}
	}
	if foundFallback {
		return platformFallback, nil
	}
	return nil, fmt.Errorf("archive does not contain the mira binary for %s/%s", goos, goarch)
}

func extractZipBinary(archive []byte, goarch string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open release archive: %w", err)
	}
	for _, file := range zr.File {
		if file.Name != fmt.Sprintf("mira-windows-%s.exe", goarch) {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("read mira binary: %w", err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("read mira binary: %w", err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("archive does not contain mira-windows-%s.exe", goarch)
}

// currentPlatformAsset returns the release asset matching the running binary.
func currentPlatformAsset() (string, error) {
	return assetForPlatform(runtime.GOOS, runtime.GOARCH)
}

// ---------------------------------------------------------------------------
// release source
// ---------------------------------------------------------------------------

// releaseSource resolves the newest published version and downloads release
// assets. It exists so tests can serve fake releases over httptest.
type releaseSource interface {
	Latest(ctx context.Context, repo string) (string, error)
	Download(ctx context.Context, repo, version, asset string) ([]byte, error)
	Checksums(ctx context.Context, repo, version string) ([]byte, error)
}

// githubReleaseSource talks to the public GitHub release published by the
// project. Asset and checksum URLs match the shell and PowerShell installers.
type githubReleaseSource struct {
	apiBase      string
	downloadBase string
	client       *http.Client
}

func (s githubReleaseSource) Latest(ctx context.Context, repo string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiBase+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", fmt.Errorf("prepare release lookup: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := s.http().Do(req)
	if err != nil {
		return "", fmt.Errorf("resolve the latest MIRA release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("resolve the latest MIRA release: GitHub returned %s", resp.Status)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode the latest MIRA release: %w", err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	if version == "" {
		return "", errors.New("the latest MIRA release has no tag")
	}
	return version, nil
}

func (s githubReleaseSource) Download(ctx context.Context, repo, version, asset string) ([]byte, error) {
	return s.fetchAsset(ctx, s.downloadBase+"/"+repo+"/releases/download/v"+version+"/"+asset, 256<<20)
}

func (s githubReleaseSource) Checksums(ctx context.Context, repo, version string) ([]byte, error) {
	return s.fetchAsset(ctx, s.downloadBase+"/"+repo+"/releases/download/v"+version+"/SHA256SUMS", 1<<20)
}

func (s githubReleaseSource) fetchAsset(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("prepare download: %w", err)
	}
	resp, err := s.http().Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: server returned %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	return data, nil
}

func (s githubReleaseSource) http() *http.Client {
	if s.client != nil {
		return s.client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// ---------------------------------------------------------------------------
// binary installation
// ---------------------------------------------------------------------------

// installBinary replaces the running executable. Unix allows renaming over a
// running binary, so the update is atomic; Windows keeps the previous binary
// beside the new one because a running image cannot be deleted.
func installBinary(current string, binary []byte, goos string) error {
	dir := filepath.Dir(current)
	tmp, err := os.CreateTemp(dir, ".mira-update-*")
	if err != nil {
		return fmt.Errorf("stage updated binary: %w", err)
	}
	staged := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(staged)
	}()
	if _, err := tmp.Write(binary); err != nil {
		return fmt.Errorf("stage updated binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		return fmt.Errorf("stage updated binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("stage updated binary: %w", err)
	}
	if goos == "windows" {
		old := current + ".old"
		_ = os.Remove(old)
		if err := os.Rename(current, old); err != nil {
			return fmt.Errorf("move the running binary aside: %w", err)
		}
	}
	if err := os.Rename(staged, current); err != nil {
		return fmt.Errorf("replace the running binary: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// daemon control
// ---------------------------------------------------------------------------

// daemonController abstracts the project-local daemon so the update flow can be
// tested without spawning a real daemon.
type daemonController interface {
	Running(ctx context.Context) (bool, error)
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
}

// localDaemonController drives the real project-local daemon.
type localDaemonController struct {
	cfg *config.Config
}

func (c localDaemonController) Running(ctx context.Context) (bool, error) {
	statePath := daemon.StatePath(c.cfg.Storage.Path)
	state, err := daemon.ReadState(statePath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read daemon state: %w", err)
	}
	token, err := daemonToken(c.cfg, false)
	if err != nil {
		return false, fmt.Errorf("read daemon token: %w", err)
	}
	client := daemon.NewClient(state.Address, token, 2*time.Second)
	if err := client.Status(ctx); err != nil {
		// A state file without a responsive daemon is stale; treat the daemon as
		// stopped instead of blocking the update on an unreachable process.
		return false, nil
	}
	return true, nil
}

func (c localDaemonController) Stop(ctx context.Context) error {
	statePath := daemon.StatePath(c.cfg.Storage.Path)
	state, err := daemon.ReadState(statePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read daemon state: %w", err)
	}
	token, err := daemonToken(c.cfg, false)
	if err != nil {
		return fmt.Errorf("read daemon token: %w", err)
	}
	client := daemon.NewClient(state.Address, token, 2*time.Second)
	if err := client.Shutdown(ctx); err != nil {
		return fmt.Errorf("stop MIRA daemon: %w", err)
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := daemon.ReadState(statePath); os.IsNotExist(err) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("timed out waiting for MIRA daemon to stop")
		case <-ticker.C:
		}
	}
}

func (c localDaemonController) Start(ctx context.Context) error {
	if _, _, err := ensureDaemon(ctx, c.cfg); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// update orchestration
// ---------------------------------------------------------------------------

type updateOptions struct {
	currentVersion string
	repo           string
	pinVersion     string
	checkOnly      bool
	source         releaseSource
	daemon         daemonController
	executablePath string
	goos           string
	goarch         string
	out            io.Writer
}

// runUpdate performs the full update sequence. The release is downloaded and
// checksum-verified before the daemon is stopped, so a failed download never
// interrupts a running instance, and the binary is replaced only once the new
// release is fully in memory.
func runUpdate(ctx context.Context, opts updateOptions) error {
	goos, goarch := opts.goos, opts.goarch
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if opts.out == nil {
		opts.out = os.Stdout
	}
	target := opts.pinVersion
	explicit := opts.pinVersion != ""
	if explicit {
		target = strings.TrimPrefix(strings.TrimSpace(target), "v")
	}
	if !explicit {
		latest, err := opts.source.Latest(ctx, opts.repo)
		if err != nil {
			return err
		}
		target = latest
		switch compareVersions(opts.currentVersion, target) {
		case 0:
			fmt.Fprintf(opts.out, "MIRA %s is up to date (latest release: %s)\n", opts.currentVersion, target)
			return nil
		case 1:
			fmt.Fprintf(opts.out, "MIRA %s is newer than release %s; nothing to do\n", opts.currentVersion, target)
			return nil
		}
	} else if compareVersions(opts.currentVersion, target) == 0 {
		fmt.Fprintf(opts.out, "MIRA %s is already the pinned version; nothing to do\n", target)
		return nil
	}
	if opts.checkOnly {
		fmt.Fprintf(opts.out, "MIRA %s is installed; release %s is available (run 'mira update' to install)\n", opts.currentVersion, target)
		return nil
	}

	asset, err := assetForPlatform(goos, goarch)
	if err != nil {
		return err
	}
	archive, err := opts.source.Download(ctx, opts.repo, target, asset)
	if err != nil {
		return err
	}
	sumsData, err := opts.source.Checksums(ctx, opts.repo, target)
	if err != nil {
		return err
	}
	sums := parseChecksums(sumsData)
	if err := verifyChecksum(asset, archive, sums); err != nil {
		return err
	}
	binary, err := extractBinary(archive, goos, goarch)
	if err != nil {
		return err
	}

	wasRunning, err := opts.daemon.Running(ctx)
	if err != nil {
		return err
	}
	if wasRunning {
		if err := opts.daemon.Stop(ctx); err != nil {
			return fmt.Errorf("update aborted before replacing the binary; %w", err)
		}
	}
	if err := installBinary(opts.executablePath, binary, goos); err != nil {
		if wasRunning {
			return fmt.Errorf("%w (run 'mira daemon start' to restore the daemon)", err)
		}
		return err
	}
	fmt.Fprintf(opts.out, "MIRA updated: %s -> %s\n", opts.currentVersion, target)
	if wasRunning {
		if err := opts.daemon.Start(ctx); err != nil {
			return fmt.Errorf("MIRA updated to %s, but the daemon could not be restarted: %w (run 'mira daemon start')", target, err)
		}
		fmt.Fprintln(opts.out, "MIRA daemon restarted on the new version.")
	} else {
		fmt.Fprintln(opts.out, "MIRA daemon was not running; the new version will be used at next start.")
	}
	return nil
}

// ---------------------------------------------------------------------------
// command
// ---------------------------------------------------------------------------

func newUpdateCmd() *cobra.Command {
	var checkOnly bool
	var pinVersion, repoOverride string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update the MIRA CLI to the latest published release",
		Long: `Downloads the latest MIRA release from GitHub, verifies its SHA-256
checksum against the published SHA256SUMS file, replaces the running binary and
restarts the project-local daemon when one is running.

The release is verified before the daemon is stopped, so a failed download or
checksum never interrupts a running instance. User data is never touched.

Use --check to only report the available version, or --version to pin a
specific release. User data is preserved.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			applyStoragePath(cfg)
			if err := normalizeStoragePath(cfg); err != nil {
				return err
			}
			executable, err := os.Executable()
			if err != nil {
				return fmt.Errorf("locate the MIRA executable: %w", err)
			}
			if resolved, err := filepath.EvalSymlinks(executable); err == nil {
				executable = resolved
			}
			repo := repoOverride
			if repo == "" {
				repo = "benoitpetit/mira"
			}
			return runUpdate(cmd.Context(), updateOptions{
				currentVersion: config.CurrentVersion,
				repo:           repo,
				pinVersion:     pinVersion,
				checkOnly:      checkOnly,
				source:         githubReleaseSource{apiBase: "https://api.github.com", downloadBase: "https://github.com"},
				daemon:         localDaemonController{cfg: cfg},
				executablePath: executable,
				out:            cmd.OutOrStdout(),
			})
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "report the available release without installing it")
	cmd.Flags().StringVar(&pinVersion, "version", "", "install a specific release version (for example 0.9.2) instead of the latest")
	cmd.Flags().StringVar(&repoOverride, "repo", "", "source repository override (default benoitpetit/mira)")
	return cmd
}
