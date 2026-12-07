package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// --- pure helpers: version ordering, platform assets, checksums, extraction ---

func TestCompareVersionsOrdersSemver(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want int
	}{
		{"equal", "0.9.1", "0.9.1", 0},
		{"older patch", "0.9.1", "0.9.2", -1},
		{"newer patch", "0.9.2", "0.9.1", 1},
		{"minor dominates patch", "0.10.0", "0.9.9", 1},
		{"major dominates", "1.0.0", "0.99.99", 1},
		{"short vs long equal prefix", "0.9", "0.9.0", 0},
		{"short older", "0.9", "0.9.1", -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compareVersions(tc.a, tc.b); got != tc.want {
				t.Fatalf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestAssetForPlatformMatchesInstallers(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
	}{
		{"linux", "amd64", "mira-linux-amd64.tar.gz"},
		{"linux", "arm64", "mira-linux-arm64.tar.gz"},
		{"darwin", "amd64", "mira-darwin-amd64.tar.gz"},
		{"darwin", "arm64", "mira-darwin-arm64.tar.gz"},
		{"windows", "amd64", "mira-windows-amd64.exe.zip"},
		{"windows", "arm64", "mira-windows-arm64.exe.zip"},
	}
	for _, tc := range cases {
		t.Run(tc.goos+"/"+tc.goarch, func(t *testing.T) {
			got, err := assetForPlatform(tc.goos, tc.goarch)
			if err != nil {
				t.Fatalf("assetForPlatform(%q, %q): unexpected error %v", tc.goos, tc.goarch, err)
			}
			if got != tc.want {
				t.Fatalf("assetForPlatform(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
			}
		})
	}
	for _, tc := range []struct{ goos, goarch string }{
		{"linux", "arm"}, {"freebsd", "amd64"}, {"windows", "386"},
	} {
		if _, err := assetForPlatform(tc.goos, tc.goarch); err == nil {
			t.Errorf("assetForPlatform(%q, %q) = nil error, want unsupported error", tc.goos, tc.goarch)
		}
	}
}

func TestParseChecksumsExtractsAssetHashes(t *testing.T) {
	data := []byte("aaaa1111  mira-linux-amd64.tar.gz\n\nbbbb2222  mira-windows-amd64.exe.zip\n")
	sums := parseChecksums(data)
	if len(sums) != 2 {
		t.Fatalf("parseChecksums returned %d entries, want 2: %v", len(sums), sums)
	}
	if sums["mira-linux-amd64.tar.gz"] != "aaaa1111" || sums["mira-windows-amd64.exe.zip"] != "bbbb2222" {
		t.Fatalf("parseChecksums = %v", sums)
	}
}

func TestVerifyChecksumAcceptsMatchingAndRejectsMismatch(t *testing.T) {
	payload := []byte("release binary payload")
	sums := map[string]string{"mira-linux-amd64.tar.gz": sha256Hex(payload)}
	if err := verifyChecksum("mira-linux-amd64.tar.gz", payload, sums); err != nil {
		t.Fatalf("verifyChecksum(matching) = %v, want nil", err)
	}
	sums["mira-linux-amd64.tar.gz"] = sha256Hex([]byte("tampered"))
	if err := verifyChecksum("mira-linux-amd64.tar.gz", payload, sums); err == nil {
		t.Fatal("verifyChecksum(mismatch) = nil, want error")
	}
	if err := verifyChecksum("missing-asset.tar.gz", payload, sums); err == nil {
		t.Fatal("verifyChecksum(missing entry) = nil, want error")
	}
}

func TestExtractBinaryReadsTarGzMember(t *testing.T) {
	plain := buildTarGz(t, [][2]string{{"README.md", "docs"}, {"mira", "new-unix-binary"}})
	got, err := extractBinary(plain, "linux", "amd64")
	if err != nil {
		t.Fatalf("extractBinary(tar.gz): %v", err)
	}
	if string(got) != "new-unix-binary" {
		t.Fatalf("extractBinary(tar.gz) = %q", got)
	}

	platformNamed := buildTarGz(t, [][2]string{{"mira-linux-amd64", "named-binary"}})
	got, err = extractBinary(platformNamed, "linux", "amd64")
	if err != nil {
		t.Fatalf("extractBinary(platform-named tar.gz): %v", err)
	}
	if string(got) != "named-binary" {
		t.Fatalf("extractBinary(platform-named tar.gz) = %q", got)
	}

	empty := buildTarGz(t, [][2]string{{"README.md", "docs"}})
	if _, err := extractBinary(empty, "linux", "amd64"); err == nil {
		t.Fatal("extractBinary(archive without binary) = nil error, want error")
	}
}

func TestExtractBinaryReadsZipMember(t *testing.T) {
	archive := buildZip(t, [][2]string{{"mira-windows-amd64.exe", "new-windows-binary"}})
	got, err := extractBinary(archive, "windows", "amd64")
	if err != nil {
		t.Fatalf("extractBinary(zip): %v", err)
	}
	if string(got) != "new-windows-binary" {
		t.Fatalf("extractBinary(zip) = %q", got)
	}
	if _, err := extractBinary(archive, "linux", "amd64"); err == nil {
		t.Fatal("extractBinary(zip for unix) = nil error, want error")
	}
}

// --- fakes ---

type fakeReleaseSource struct {
	latest    string
	latestErr error
	archives  map[string][]byte // asset name -> archive bytes
	sums      map[string]string // version -> SHA256SUMS body
	fetches   []string
}

func (f *fakeReleaseSource) Latest(ctx context.Context, repo string) (string, error) {
	f.fetches = append(f.fetches, "latest")
	if f.latestErr != nil {
		return "", f.latestErr
	}
	return f.latest, nil
}

func (f *fakeReleaseSource) Download(ctx context.Context, repo, version, asset string) ([]byte, error) {
	f.fetches = append(f.fetches, "download:"+asset)
	if data, ok := f.archives[asset]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("asset %s not found on fake source", asset)
}

func (f *fakeReleaseSource) Checksums(ctx context.Context, repo, version string) ([]byte, error) {
	f.fetches = append(f.fetches, "checksums")
	if body, ok := f.sums[version]; ok {
		return []byte(body), nil
	}
	return nil, fmt.Errorf("no SHA256SUMS for version %s", version)
}

type fakeDaemonController struct {
	running  bool
	stopped  int
	started  int
	startErr error
}

func (f *fakeDaemonController) Running(ctx context.Context) (bool, error) { return f.running, nil }
func (f *fakeDaemonController) Stop(ctx context.Context) error {
	f.stopped++
	f.running = false
	return nil
}
func (f *fakeDaemonController) Start(ctx context.Context) error {
	f.started++
	f.running = true
	return f.startErr
}

// --- unit: github release source over httptest ---

func TestGitHubReleaseSourceReadsLatestAndDownloads(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/benoitpetit/mira/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") == "" {
			t.Error("latest release request should send the GitHub accept header")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.9.2"})
	})
	api := httptest.NewServer(mux)
	defer api.Close()
	downloads := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/benoitpetit/mira/releases/download/v0.9.2/mira-linux-amd64.tar.gz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("archive-bytes"))
	}))
	defer downloads.Close()

	source := githubReleaseSource{apiBase: api.URL, downloadBase: downloads.URL}
	version, err := source.Latest(context.Background(), "benoitpetit/mira")
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if version != "0.9.2" {
		t.Fatalf("Latest = %q, want 0.9.2", version)
	}
	data, err := source.Download(context.Background(), "benoitpetit/mira", "0.9.2", "mira-linux-amd64.tar.gz")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if string(data) != "archive-bytes" {
		t.Fatalf("Download = %q", data)
	}
}

func TestGitHubReleaseSourceSurfacesErrors(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer api.Close()
	source := githubReleaseSource{apiBase: api.URL, downloadBase: "unused"}
	if _, err := source.Latest(context.Background(), "benoitpetit/mira"); err == nil {
		t.Fatal("Latest(github 403) = nil error, want error")
	}
}

// --- unit: installBinary replaces the running executable atomically (unix) ---

func TestInstallBinaryReplacesExecutableOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix executable mode bits are not preserved on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "mira")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("seed executable: %v", err)
	}
	if err := installBinary(target, []byte("new-binary"), "linux"); err != nil {
		t.Fatalf("installBinary: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(data) != "new-binary" {
		t.Fatalf("replaced binary content = %q, want new-binary", data)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat replaced binary: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("replaced binary mode = %v, want 0755", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("installBinary left %d files behind (%v), want only the binary", len(entries), entries)
	}
}

// --- orchestration ---

func updateTestOptions(t *testing.T, source releaseSource, controller daemonController) updateOptions {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "mira")
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("seed executable: %v", err)
	}
	return updateOptions{
		currentVersion: "0.9.1",
		repo:           "benoitpetit/mira",
		source:         source,
		daemon:         controller,
		executablePath: target,
		goos:           "linux",
		goarch:         "amd64",
		out:            &strings.Builder{},
	}
}

func TestRunUpdateReplacesBinaryAndRestartsDaemon(t *testing.T) {
	payload := []byte("new-unix-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex(archive))
	source := &fakeReleaseSource{latest: "0.9.2", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.2": sums}}
	controller := &fakeDaemonController{running: true}
	opts := updateTestOptions(t, source, controller)

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate: %v", err)
	}
	data, err := os.ReadFile(opts.executablePath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(data) != "new-unix-binary" {
		t.Fatalf("binary content = %q, want new-unix-binary", data)
	}
	if controller.stopped != 1 || controller.started != 1 {
		t.Fatalf("daemon stop=%d start=%d, want 1/1", controller.stopped, controller.started)
	}
	if strings.Contains(opts.out.(*strings.Builder).String(), "up to date") {
		t.Fatal("update report should not claim up to date")
	}
}

func TestRunUpdateStopsDaemonOnlyAfterChecksumPasses(t *testing.T) {
	payload := []byte("new-unix-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex([]byte("tampered")))
	source := &fakeReleaseSource{latest: "0.9.2", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.2": sums}}
	controller := &fakeDaemonController{running: true}
	opts := updateTestOptions(t, source, controller)

	err := runUpdate(context.Background(), opts)
	if err == nil {
		t.Fatal("runUpdate(checksum mismatch) = nil error, want error")
	}
	data, readErr := os.ReadFile(opts.executablePath)
	if readErr != nil {
		t.Fatalf("read binary after aborted update: %v", readErr)
	}
	if string(data) != "old-binary" {
		t.Fatalf("aborted update still replaced the binary: %q", data)
	}
	if controller.stopped != 0 || controller.started != 0 {
		t.Fatalf("failed update touched the daemon (stop=%d start=%d)", controller.stopped, controller.started)
	}
}

func TestRunUpdateSkipsWhenUpToDate(t *testing.T) {
	source := &fakeReleaseSource{latest: "0.9.1", archives: map[string][]byte{"mira-linux-amd64.tar.gz": []byte("unused")}, sums: map[string]string{}}
	controller := &fakeDaemonController{running: true}
	opts := updateTestOptions(t, source, controller)

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(up to date): %v", err)
	}
	for _, fetch := range source.fetches {
		if strings.HasPrefix(fetch, "download:") || fetch == "checksums" {
			t.Fatalf("up-to-date check downloaded %q", fetch)
		}
	}
	if controller.stopped != 0 || controller.started != 0 {
		t.Fatalf("up-to-date check touched the daemon (stop=%d start=%d)", controller.stopped, controller.started)
	}
	if !strings.Contains(opts.out.(*strings.Builder).String(), "up to date") {
		t.Fatal("up-to-date report missing")
	}
}

func TestRunUpdateCheckOnlyLeavesSystemUntouched(t *testing.T) {
	source := &fakeReleaseSource{latest: "0.9.2", archives: map[string][]byte{"mira-linux-amd64.tar.gz": []byte("unused")}, sums: map[string]string{}}
	controller := &fakeDaemonController{running: true}
	opts := updateTestOptions(t, source, controller)
	opts.checkOnly = true

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(--check): %v", err)
	}
	for _, fetch := range source.fetches {
		if strings.HasPrefix(fetch, "download:") || fetch == "checksums" {
			t.Fatalf("--check downloaded %q", fetch)
		}
	}
	if controller.stopped != 0 || controller.started != 0 {
		t.Fatalf("--check touched the daemon (stop=%d start=%d)", controller.stopped, controller.started)
	}
	data, err := os.ReadFile(opts.executablePath)
	if err != nil || string(data) != "old-binary" {
		t.Fatalf("--check modified the binary: %q err=%v", data, err)
	}
}

func TestRunUpdatePinnedVersionOverridesLatest(t *testing.T) {
	payload := []byte("pinned-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex(archive))
	source := &fakeReleaseSource{latest: "9.9.9", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.2": sums}}
	controller := &fakeDaemonController{}
	opts := updateTestOptions(t, source, controller)
	opts.pinVersion = "0.9.2"

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(pinned): %v", err)
	}
	data, _ := os.ReadFile(opts.executablePath)
	if string(data) != "pinned-binary" {
		t.Fatalf("pinned update content = %q", data)
	}
	if controller.started != 0 {
		t.Fatal("daemon was not running and must not be started by the update")
	}
}

func TestRunUpdateDowngradesWithExplicitPin(t *testing.T) {
	payload := []byte("downgraded-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex(archive))
	source := &fakeReleaseSource{latest: "9.9.9", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.0": sums}}
	controller := &fakeDaemonController{}
	opts := updateTestOptions(t, source, controller)
	opts.pinVersion = "0.9.0"

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(downgrade): %v", err)
	}
	data, _ := os.ReadFile(opts.executablePath)
	if string(data) != "downgraded-binary" {
		t.Fatalf("downgraded content = %q", data)
	}
}

func TestRunUpdatePinnedSameVersionDoesNothing(t *testing.T) {
	source := &fakeReleaseSource{latest: "9.9.9", archives: map[string][]byte{"mira-linux-amd64.tar.gz": []byte("unused")}, sums: map[string]string{"0.9.1": "deadbeef  mira-linux-amd64.tar.gz\n"}}
	controller := &fakeDaemonController{running: true}
	opts := updateTestOptions(t, source, controller)
	opts.pinVersion = "0.9.1"

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(pinned same version): %v", err)
	}
	for _, fetch := range source.fetches {
		if strings.HasPrefix(fetch, "download:") || fetch == "checksums" {
			t.Fatalf("pinned same-version check downloaded %q", fetch)
		}
	}
	if controller.stopped != 0 || controller.started != 0 {
		t.Fatal("pinned same-version check must not touch the daemon")
	}
}

func TestRunUpdatePinAcceptsVTagPrefix(t *testing.T) {
	payload := []byte("pinned-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex(archive))
	source := &fakeReleaseSource{latest: "0.9.1", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.2": sums}}
	controller := &fakeDaemonController{}
	opts := updateTestOptions(t, source, controller)
	opts.pinVersion = "v0.9.2"

	if err := runUpdate(context.Background(), opts); err != nil {
		t.Fatalf("runUpdate(v-prefixed pin): %v", err)
	}
	data, _ := os.ReadFile(opts.executablePath)
	if string(data) != "pinned-binary" {
		t.Fatalf("v-prefixed pin content = %q", data)
	}
}

// --- installBinary windows branch (exercised on unix through the goos param) ---

func TestInstallBinaryWindowsBranchKeepsPreviousBinary(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "mira.exe")
	if err := os.WriteFile(target, []byte("old-windows-binary"), 0o755); err != nil {
		t.Fatalf("seed executable: %v", err)
	}
	if err := installBinary(target, []byte("new-windows-binary"), "windows"); err != nil {
		t.Fatalf("installBinary(windows branch): %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(data) != "new-windows-binary" {
		t.Fatalf("replaced binary content = %q", data)
	}
	previous, err := os.ReadFile(target + ".old")
	if err != nil {
		t.Fatalf("read .old backup: %v", err)
	}
	if string(previous) != "old-windows-binary" {
		t.Fatalf(".old backup content = %q, want old-windows-binary", previous)
	}
}

func TestRunUpdateLeavesDaemonDownReportWhenStartFails(t *testing.T) {
	payload := []byte("new-unix-binary")
	archive := buildTarGz(t, [][2]string{{"mira", string(payload)}})
	sums := fmt.Sprintf("%s  mira-linux-amd64.tar.gz\n", sha256Hex(archive))
	source := &fakeReleaseSource{latest: "0.9.2", archives: map[string][]byte{"mira-linux-amd64.tar.gz": archive}, sums: map[string]string{"0.9.2": sums}}
	controller := &fakeDaemonController{running: true, startErr: errors.New("port busy")}
	opts := updateTestOptions(t, source, controller)

	err := runUpdate(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "mira daemon start") {
		t.Fatalf("runUpdate(start failure) = %v, want guidance error mentioning mira daemon start", err)
	}
	data, _ := os.ReadFile(opts.executablePath)
	if string(data) != "new-unix-binary" {
		t.Fatal("binary must stay replaced even when the daemon restart fails")
	}
}

// --- helpers ---

func buildTarGz(t *testing.T, files [][2]string) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := gzip.NewWriter(&raw)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o755, Size: int64(len(f[1]))}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatalf("tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return raw.Bytes()
}

func buildZip(t *testing.T, files [][2]string) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := zip.NewWriter(&raw)
	for _, f := range files {
		w, err := zw.Create(f[0])
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write([]byte(f[1])); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return raw.Bytes()
}
