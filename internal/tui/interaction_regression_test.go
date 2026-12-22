package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/senilio/zappr/internal/config"
	"github.com/senilio/zappr/internal/model"
)

func TestSortRetainsRepositoryAndNumber(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Repo: "org/a", Number: 1}, {Repo: "org/b", Number: 1}}, 1)
	m.mode, m.settingsCursor = ModeSettings, 1
	m = pressSpecial(m, tea.KeyEnter)
	if pr, _ := m.current(); pr.Repo != "org/b" {
		t.Fatalf("sort switched to %s", pr.Repo)
	}
}

func TestHidingSelectedDraftLoadsReplacement(t *testing.T) {
	cfg := config.Default()
	cfg.HideDrafts = false
	m, _ := configuredModel(t, cfg, true)
	m.prs[0].Draft = true
	m.allPRs = append(m.prs, model.PullRequest{Repo: "org/repo", Number: 2})
	m.mode = ModeSettings
	m = pressSpecial(m, tea.KeyEnter)
	if m.diffRequest == 0 || m.diffLoadKey != "org/repo#2" || m.detailsLoadKey == "" {
		t.Fatal("replacement PR was selected without requesting its diff and details")
	}
}

func TestCommentEditorKeepsUnicodeAndIgnoresBackgroundClicks(t *testing.T) {
	m := pressKey(scrollModel(t, 2), "c")
	m = pressKey(m, "é")
	if m.comment != "é" {
		t.Errorf("typed comment = %q", m.comment)
	}
	next, _ := m.Update(tea.PasteMsg{Content: "a🙂"})
	m = pressSpecial(next.(Model), tea.KeyBackspace)
	if !strings.HasSuffix(m.comment, "a") {
		t.Errorf("backspace corrupted comment: %q", m.comment)
	}
	m = clickMouse(m, 3, 5)
	if m.mode != ModeComment || m.selected != 0 {
		t.Fatal("click escaped the editor and changed the selection")
	}
}

func TestInvalidatedCommentTypingCannotApproveReplacement(t *testing.T) {
	m, provider, a, _ := observationModel(t)
	m = pressKey(m, "c")
	m = deliver(m, testPRRemoval(a, 1))
	for _, key := range []string{"L", "A", "enter"} {
		m = updateKey(m, key)
	}
	if provider.approvals != 0 {
		t.Fatal("late comment text approved the replacement PR")
	}
	updateKey(m, "A")
	if provider.approvals != 1 {
		t.Fatal("normal input did not resume after submission")
	}
}

func TestRepeatedEnterCannotConfirmTwoAtlantisPrompts(t *testing.T) {
	m, provider, _, b := queuedPlanModel(t, true)
	m, first := keyUpdate(m, "P")
	checked := commandResult[prActionResult](t, first)
	m = pressSpecial(m, tea.KeyDown)
	m, second := keyUpdate(m, "P")
	provider.getPR = b
	m = deliver(m, checked)
	m = deliver(m, commandResult[prActionResult](t, second))
	m, cmd := keyUpdate(m, "enter")
	if cmd == nil || m.pendingPRAction() == nil {
		t.Fatal("expected second confirmation after first recheck started")
	}
	if _, cmd := keyUpdate(m, "enter"); cmd != nil {
		t.Fatal("repeated Enter confirmed another PR")
	}
}

func TestClickResumesAfterInvalidatedComment(t *testing.T) {
	m, _, a, _ := observationModel(t)
	m.width, m.height = 160, 40
	m = deliver(pressKey(m, "c"), testPRRemoval(a, 1))
	m = clickMouse(m, 3, 2)
	assertMode(t, pressKey(m, "c"), ModeComment)
}

func TestDiffWheelAndKeysShareHorizontalPosition(t *testing.T) {
	m := scrollModel(t, 1)
	m.focus, m.diff = FocusDiff, strings.Repeat("x", 500)
	m.resizeViewports()
	m = pressSpecial(m, tea.KeyRight)
	if FilterMouseWheel(m, wheel(tea.MouseWheelLeft)) == nil {
		t.Error("wheel cannot undo keyboard pan")
	}
	next, _ := m.Update(wheel(tea.MouseWheelRight))
	if next.(Model).diffXOffset <= m.diffXOffset {
		t.Error("wheel did not pan rendered diff")
	}
}

func TestInboxTopRestoresSelectionAfterManualScroll(t *testing.T) {
	m := pressSpecial(scrollModel(t, 50), tea.KeyPgDown)
	if m.inboxVP.YOffset() == 0 {
		t.Fatal("expected manual scroll")
	}
	m = pressKey(m, "g")
	if m.inboxVP.YOffset() != 0 {
		t.Fatal("selected first row still off screen")
	}
}

func TestFileExpansionEndsWhenLeavingFile(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.prs[0].HeadRefOID = "head"
	m.prs[0].Files = []model.ChangedFile{{Path: "a"}, {Path: "b"}}
	m.focus, m.diff = FocusSummary, "diff"
	m = pressKey(m, "x")
	for _, next := range []Model{pressSpecial(m, tea.KeyDown), pressShift(m, tea.KeyDown), pressKey(m, "2")} {
		if next.diffMode == DiffModeFile {
			t.Errorf("file expansion survived navigation: file=%d mode=%s", next.fileIndex, next.summaryMode)
		}
	}
}

func TestEmptyFileCompletesLoading(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.prs[0].HeadRefOID = "head"
	m.prs[0].Files = []model.ChangedFile{{Path: "empty"}}
	m, cmd := keyUpdate(m, "x")
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.diffPlaceholder() == "loading file…" {
		t.Fatal("empty file still loading after successful response")
	}
	m = pressKey(m, "x")
	if _, cmd := keyUpdate(m, "x"); cmd != nil {
		t.Fatal("empty file fetched again after successful response")
	}
}

func TestPlanCommandClosesPaletteWhenNoReport(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.prs[0].ConversationCommentsLoaded = true
	m = pressSpecial(openCommandAndType(m, "summary-plan"), tea.KeyEnter)
	if m.mode == ModeCommand || m.commandInput != "" {
		t.Fatal("command palette stayed open over the plan result")
	}
}

func TestPaletteExecutesHighlightedCommandOverPrefix(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["comment-a"] = config.ActionConfig{Operation: "comment", Comment: "first", Commands: []string{"send"}}
	cfg.Actions["comment-b"] = config.ActionConfig{Operation: "comment", Comment: "second", Commands: []string{"send-more"}}
	m, _ := configuredModel(t, cfg, true)
	m = pressSpecial(openCommandAndType(m, "send"), tea.KeyDown)
	m = pressSpecial(m, tea.KeyEnter)
	if m.pendingAction.Comment != "second" {
		t.Fatalf("selected send-more but dispatched %q", m.pendingAction.Comment)
	}
}

func TestPaletteHighlightsExactMatchBeforeLongerAlias(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["comment-a"] = config.ActionConfig{Operation: "comment", Comment: "first", Commands: []string{"send-more"}}
	cfg.Actions["comment-b"] = config.ActionConfig{Operation: "comment", Comment: "second", Commands: []string{"send"}}
	m, _ := configuredModel(t, cfg, true)
	if matches := m.actions.matchingCommands("send"); matches[0].alias != "send" {
		t.Fatal("exact command does not match highlighted command")
	}
}

func TestDiffToggleRetriesFailedLoad(t *testing.T) {
	m := scrollModel(t, 1)
	m.diffLoadKey = prRefreshKey(m.prs[0])
	m.diffLoadErr = "network error"
	m = pressKey(pressKey(m, "v"), "v")
	if m.diffRequest == 0 {
		t.Fatal("reopening diff did not retry failed load")
	}
}

func TestNarrowFocusShowsActivePane(t *testing.T) {
	m := scrollModel(t, 1)
	m.width = minMediumWidth - 1
	m = pressSpecial(pressSpecial(m, tea.KeyTab), tea.KeyTab)
	if m.focus != FocusDiff || !m.isFullscreenDiff() {
		t.Fatal("focus moved to hidden diff")
	}
}

func TestNarrowReopenLoadsSelectedCommit(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width, m.height = minMediumWidth-1, 24
	m.diff = "PR diff"
	m.prs[0].Commits = []model.PRCommit{{OID: "commit"}}
	m = pressKey(pressKey(m, "v"), "v")
	m = pressKey(pressKey(m, "2"), "v")
	if m.commitDiffRequest == 0 {
		t.Fatal("fullscreen diff never requested the selected commit")
	}
}

func TestLateDiffKeepsDescriptionScroll(t *testing.T) {
	m := scrollModel(t, 1)
	m.prs[0].Body = strings.Repeat("description\n", 120)
	m = pressKey(m, "d")
	m.diffVP.SetYOffset(10)
	pr := m.prs[0]
	m = deliver(m, diffMsg{repo: pr.Repo, number: pr.Number, key: prRefreshKey(pr), rendered: "diff"})
	if m.diffVP.YOffset() != 10 {
		t.Fatal("late diff scrolled description to the top")
	}
}

func TestClosingDiffDuringFileLoadDoesNotStrandReopen(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width, m.height = 160, 40
	m.prs[0].HeadRefOID = "head"
	m.prs[0].Files = []model.ChangedFile{{Path: "a"}}
	m.diff = "diff"
	m, cmd := keyUpdate(m, "x")
	m = deliver(pressKey(m, "v"), cmd())
	m = pressKey(m, "v")
	if m.diffPlaceholder() == "loading file…" && m.fileRequest == 0 {
		t.Fatal("reopened pane waits for discarded file response")
	}
}
