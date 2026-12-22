package tui

import (
	"strings"
	"testing"

	"github.com/senilio/zappr/internal/model"
)

func TestFullFileHunkContentAndLineNumbers(t *testing.T) {
	m := minimalModel()
	for _, tc := range []struct{ patch, content, want string }{
		{"--- a/file\n+++ b/file\n@@ -1 +1,2 @@\n---old\n+++new\n+next", "++new\nnext\n", "-  │ --old\n+1 │ ++new\n+2 │ next"},
		{"@@ -2 +1,0 @@\n-old", "first\nlast\n", " 1 │ first\n-  │ old\n 2 │ last"},
		{"@@ -1 +0,0 @@\n-old", "last\n", "-  │ old\n 1 │ last"},
		{"@@ -1 +0,0 @@\n-old", "", "-  │ old"},
		{"@@ -1,2 +1,2 @@\n first\n-old\n+", "first\n\n", " 1 │ first\n-  │ old\n+2 │ "},
	} {
		if got := stripANSI(m.renderFullFileContent(tc.content, diffFileMarks(tc.patch))); got != tc.want {
			t.Errorf("patch %q: got %q, want %q", tc.patch, got, tc.want)
		}
	}
}

func TestLoadedEmptyFileStopsShowingLoading(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Files: []model.ChangedFile{{Path: "empty"}}}}, 0)
	m.diffEnabled, m.diffMode = true, DiffModeFile
	m.fileContentKey = m.selectedFileContentKey()
	if got := strings.TrimSpace(stripANSI(m.diffPanel(80, 10))); got != "empty file" {
		t.Fatalf("loaded zero-byte file: %q", got)
	}
}

func TestDiffPanReachesTextAfterTab(t *testing.T) {
	m := minimalModel()
	m.diffVP.SetWidth(8)
	m.diff = "a\tEND"
	m.diffXOffset = m.maxDiffXOffset()
	if got := stripANSI(m.renderDiffViewport(8, 1)); got != "     END" {
		t.Fatalf("rightmost columns: %q", got)
	}
}

func TestFileAndDiffRowsDiscardTerminalControls(t *testing.T) {
	m := minimalModel()
	const text = "before\x1b[2J\x1b]8;;https://invalid.example/\x1b\\after"
	for _, row := range []string{text, m.renderFullFileContent(text, diffMarks{})} {
		m.diff = row
		got := stripANSI(m.renderDiffViewport(60, 1))
		if strings.Contains(got, "\x1b") || !strings.Contains(got, "beforeafter") {
			t.Errorf("unexpected terminal controls or missing text: %q", got)
		}
	}
}

func TestHelpSearchIgnoresStyleCodes(t *testing.T) {
	m := scrollModel(t, 3)
	m.helpInput = "[1m"
	if got := m.helpPanel(); got != "" {
		t.Fatalf("matched ANSI styles in help: %q", got)
	}
}

func TestMarkdownLineBreaksAroundInlineStyles(t *testing.T) {
	m := minimalModel()
	for _, body := range []string{"first  \nsecond", "**first**\n**second**", "first<br>second"} {
		if got := stripANSI(m.renderCommentMarkdown(body)); got != "first\nsecond" {
			t.Errorf("%q rendered as %q", body, got)
		}
	}
}

func TestCommentEditorFitsScreenAndKeepsDraftTailVisible(t *testing.T) {
	m := pressKey(scrollModel(t, 1), "c")
	m.comment = strings.Repeat("draft line\n", m.height) + "last word"
	view := m.View().Content
	if strings.Count(view, "\n")+1 != m.height || !strings.Contains(view, "last word") || !strings.Contains(view, "submit") {
		t.Fatalf("editor clipped the draft or exceeded the terminal height: %d rows", strings.Count(view, "\n")+1)
	}
}
