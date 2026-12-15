package config

import (
	"strings"
	"testing"
)

func TestCopyURLConfigRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg, err := Parse([]byte("copy_url:\n  files: file\n  comments: ask\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := CopyURLConfig{Files: CopyURLFile, Commits: CopyURLPR, Comments: CopyURLAsk}
	if loaded.CopyURL != want {
		t.Fatalf("reloaded copy_url = %+v, want %+v", loaded.CopyURL, want)
	}
}

func TestCopyURLConfigRejectsInvalidTargets(t *testing.T) {
	for _, entry := range []struct{ field, value string }{
		{"files", "commit"},
		{"commits", "comment"},
		{"comments", "file"},
		{"comments", `""`},
		{"comments", "null"},
		{"files", "[file]"},
	} {
		t.Run(entry.field+"="+entry.value, func(t *testing.T) {
			_, err := Parse([]byte("copy_url:\n  " + entry.field + ": " + entry.value + "\n"))
			if err == nil || !strings.Contains(err.Error(), "copy_url."+entry.field) {
				t.Fatalf("want error naming copy_url.%s, got %v", entry.field, err)
			}
		})
	}
}

func TestCopyURLConfigRejectsInvalidSection(t *testing.T) {
	for _, value := range []string{"[pr]", "pr"} {
		t.Run(value, func(t *testing.T) {
			_, err := Parse([]byte("copy_url: " + value + "\n"))
			if err == nil || !strings.Contains(err.Error(), "copy_url") {
				t.Fatalf("want error naming copy_url, got %v", err)
			}
		})
	}
}
