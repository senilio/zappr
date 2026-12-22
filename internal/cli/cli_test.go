package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/senilio/zappr/internal/app"
	"github.com/senilio/zappr/internal/cache"
	"github.com/senilio/zappr/internal/config"
)

func TestHelpWorksWithBrokenConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := config.Init(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("theme: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	var runErr error
	output := captureStdout(t, func() { runErr = Run([]string{"--help"}) })
	if runErr != nil || output != usageText() {
		t.Fatalf("help: %q, error: %v", output, runErr)
	}
}

func TestCacheCommandClosesDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := Run([]string{"cache", "status"}); err != nil {
		t.Fatal(err)
	}
	path, err := config.DefaultCachePath()
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-shm", "-wal"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("SQLite sidecar %s remains after last connection closed: %v", suffix, err)
		}
	}
}

func TestCacheStatusReportsReadFailure(t *testing.T) {
	store, err := cache.OpenSQLite(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := runCache(app.New(nil, store), []string{"status"}); err == nil {
		t.Fatal("cache status succeeded on closed database")
	}
}

func TestEnsureWritablePreservesCustomParent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cache.PrepareFile(filepath.Join(dir, "custom.db")); err != nil {
		t.Fatal(err)
	}
	if mode := writableFileMode(t, dir); mode != 0o755 {
		t.Fatalf("custom directory mode changed to %o", mode)
	}
}

func TestEnsureWritablePrivateModes(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "zappr")
	path := filepath.Join(dir, "zappr.db")

	if err := cache.PrepareFile(path); err != nil {
		t.Fatalf("ensureWritable: %v", err)
	}
	if mode := writableFileMode(t, dir); mode != 0o700 {
		t.Fatalf("cache directory mode = %o, want 700", mode)
	}
	if mode := writableFileMode(t, path); mode != 0o600 {
		t.Fatalf("cache file mode = %o, want 600", mode)
	}

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod cache directory: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod cache file: %v", err)
	}
	if err := cache.PrepareFile(path); err != nil {
		t.Fatalf("ensureWritable existing file: %v", err)
	}
	if mode := writableFileMode(t, dir); mode != 0o700 {
		t.Fatalf("corrected cache directory mode = %o, want 700", mode)
	}
	if mode := writableFileMode(t, path); mode != 0o600 {
		t.Fatalf("corrected cache file mode = %o, want 600", mode)
	}
}

func TestUsageTextOmitsAIReview(t *testing.T) {
	text := usageText()
	if !strings.Contains(text, "r refresh") || !strings.Contains(text, "up/down navigate") {
		t.Fatalf("usage text = %q, want refresh command", text)
	}
	if strings.Contains(strings.ToLower(text), "ai review") || strings.Contains(text, ":ai") {
		t.Fatalf("usage text = %q, contains AI review", text)
	}
}

func TestUsageTextOnlyIncludesThreeSummaryShortcuts(t *testing.T) {
	text := usageText()
	if !strings.Contains(text, "1/2/3 summary") || strings.Contains(text, "1/2/3/4") {
		t.Fatalf("usage text should show only three summary shortcuts: %q", text)
	}
}

func TestNewAppUsesGitHubAndCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	zappr, closeCache, err := newApp(config.Default())
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	if zappr.GitHub == nil || zappr.Cache == nil {
		t.Fatalf("missing GitHub provider or cache: %#v", zappr)
	}
	_, ok := zappr.Cache.(*cache.SQLiteStore)
	if !ok {
		t.Fatalf("cache = %T, want SQLiteStore", zappr.Cache)
	}
	if err := closeCache(); err != nil {
		t.Fatalf("close cache: %v", err)
	}
}

func TestConfigInitDoesNotPreloadConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	path, err := config.DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath: %v", err)
	}
	output := captureStdout(t, func() {
		if err := Run([]string{"config", "init"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
	})
	if output != "created "+path+"\n" {
		t.Fatalf("output = %q, want created path", output)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = write
	defer func() { os.Stdout = old }()
	fn()
	if err := write.Close(); err != nil {
		t.Fatalf("close stdout: %v", err)
	}
	output, err := io.ReadAll(read)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	return string(output)
}

func writableFileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}
