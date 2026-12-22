package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/senilio/zappr/internal/app"
	"github.com/senilio/zappr/internal/cache"
	"github.com/senilio/zappr/internal/config"
	"github.com/senilio/zappr/internal/github"
	"github.com/senilio/zappr/internal/model"
	"github.com/senilio/zappr/internal/tui/theme"
)

type commentRecordingGitHub struct {
	comments         []string
	commentTargets   []app.PRKey
	approvals        int
	autoMerge        []bool
	autoMergeTargets []string
	drafts           []bool
	actionErr        error
	listedPRs        []model.PullRequest
	commitDiffSHAs   []string
	getPR            model.PullRequest
	getPRErr         error
	actionCheckErr   error
	evidenceErr      error
	commentErr       error
	listIncomplete   bool
	prCalls          []string
}

func (f *commentRecordingGitHub) ListPRs(context.Context, string) ([]model.PullRequest, bool, error) {
	return f.listedPRs, !f.listIncomplete, nil
}

func (f *commentRecordingGitHub) GetPR(_ context.Context, _ string, number int) (model.PullRequest, error) {
	f.prCalls = append(f.prCalls, fmt.Sprintf("get:%d", number))
	return f.getPR, f.getPRErr
}

func (f *commentRecordingGitHub) CheckPRAction(_ context.Context, _ string, number int, guarded bool) (github.PRActionCheck, error) {
	f.prCalls = append(f.prCalls, fmt.Sprintf("verify:%d:%t", number, guarded))
	return github.PRActionCheck{PR: f.getPR, ChecksKnown: guarded, EvidenceErr: f.evidenceErr}, f.actionCheckErr
}

func (f *commentRecordingGitHub) GetDiff(context.Context, string, int) (string, error) {
	return "", nil
}

func (f *commentRecordingGitHub) GetCommitDiff(_ context.Context, _ string, sha string) (string, error) {
	f.commitDiffSHAs = append(f.commitDiffSHAs, sha)
	return "", nil
}

func (f *commentRecordingGitHub) GetFileContent(context.Context, string, string, string) (string, error) {
	return "", nil
}

func (f *commentRecordingGitHub) Approve(context.Context, string, int, string) error {
	f.approvals++
	return nil
}

func (f *commentRecordingGitHub) Comment(_ context.Context, repo string, number int, body string) error {
	f.prCalls = append(f.prCalls, fmt.Sprintf("comment:%d:%s", number, body))
	f.comments = append(f.comments, body)
	f.commentTargets = append(f.commentTargets, app.PRKey{Repo: repo, Number: number})
	return f.commentErr
}

func (f *commentRecordingGitHub) ToggleDraft(_ context.Context, _ string, _ int, draft bool) error {
	f.drafts = append(f.drafts, draft)
	return f.actionErr
}

func (f *commentRecordingGitHub) ToggleAutoMerge(_ context.Context, repo string, number int, enabled bool) error {
	f.autoMerge = append(f.autoMerge, enabled)
	f.autoMergeTargets = append(f.autoMergeTargets, fmt.Sprintf("%s#%d", repo, number))
	return f.actionErr
}

func (f *commentRecordingGitHub) ClosePR(context.Context, string, int, string) error { return nil }

func (f *commentRecordingGitHub) UpdateBranch(context.Context, string, int) error { return nil }

func (f *commentRecordingGitHub) RequestChanges(context.Context, string, int, string) error {
	return nil
}

func (f *commentRecordingGitHub) MergePR(context.Context, string, int) error { return nil }

func TestMergePRCmdReportsMergeRequested(t *testing.T) {
	provider := &commentRecordingGitHub{}
	msg := mergePRCmd(app.New(provider, nil), model.PullRequest{Repo: "owner/repo", Number: 123}, 0, 0)()

	action, ok := msg.(actionMsg)
	if !ok {
		t.Fatalf("message = %T, want actionMsg", msg)
	}
	if action.message != "merge requested for owner/repo#123" {
		t.Fatalf("message = %q, want merge requested status", action.message)
	}
}

func TestFilterPRsShowsDraftsByDefault(t *testing.T) {
	prs := []model.PullRequest{
		{Number: 1, Draft: true},
		{Number: 2},
		{Number: 3, Draft: true},
	}

	got := filterPRs(prs, false)

	if len(got) != 3 {
		t.Fatalf("filterPRs = %#v, want all PRs", got)
	}
}

func TestFilterPRsCanHideDrafts(t *testing.T) {
	prs := []model.PullRequest{
		{Number: 1, Draft: true},
		{Number: 2},
		{Number: 3, Draft: true},
	}

	got := filterPRs(prs, true)

	if len(got) != 1 || got[0].Number != 2 {
		t.Fatalf("filterPRs = %#v, want only PR #2", got)
	}
}

func TestSettingsToggleCanHideDrafts(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Draft: true},
		{Number: 2},
	}, 0)
	m.mode = ModeSettings
	m.prevMode = ModeInbox

	m = pressSpecial(m, tea.KeySpace)

	if !m.hideDrafts {
		t.Fatal("hideDrafts should be enabled")
	}
	if len(m.prs) != 1 || m.prs[0].Number != 2 {
		t.Fatalf("prs = %#v, want only non-draft PR", m.prs)
	}
}

func TestSettingsCanCycleSortMode(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 2}, {Number: 1}}, 0)
	m.mode = ModeSettings
	m.settingsCursor = 1

	m = pressSpecial(m, tea.KeySpace)

	if m.sortMode != app.SortNumber {
		t.Fatalf("sortMode = %s, want number", m.sortMode)
	}
	if m.prs[0].Number != 2 {
		t.Fatalf("prs = %#v, want sorted by number descending", m.prs)
	}
}

func TestSettingsSortModePersistsToConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	m := modelWithPRs([]model.PullRequest{{Number: 2}, {Number: 1}}, 0)
	m.mode = ModeSettings
	m.settingsCursor = 1

	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("cycling sort mode should return a save command")
	}
	cmd()

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.Sort != app.SortNumber.String() {
		t.Fatalf("cfg.Sort = %q, want %q", cfg.Sort, app.SortNumber.String())
	}
}

func TestSettingsHideDraftsPersistsToConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	m := modelWithPRs([]model.PullRequest{{Number: 1, Draft: true}, {Number: 2}}, 0)
	m.mode = ModeSettings

	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("toggling draft visibility should return a save command")
	}
	cmd()

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !cfg.HideDrafts || !m.hideDrafts {
		t.Fatalf("hide drafts = config:%v model:%v, want true", cfg.HideDrafts, m.hideDrafts)
	}
}

func TestNewLoadsSortModeFromConfig(t *testing.T) {
	zappr := app.New(nil, nil)
	cfg := config.Default()
	cfg.Sort = "number"
	m, err := New(zappr, "org/repo", 0, "", cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if m.sortMode != app.SortNumber {
		t.Fatalf("sortMode = %s, want number", m.sortMode)
	}
}

func TestNewDefaultsPollInterval(t *testing.T) {
	m, err := New(app.New(nil, nil), "org/repo", 0, "", config.Default())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if m.pollEvery != 30*time.Second {
		t.Fatalf("pollEvery = %s, want 30s", m.pollEvery)
	}
}

func TestNewLoadsHideDraftsFromConfig(t *testing.T) {
	zappr := app.New(nil, nil)
	cfg := config.Default()
	cfg.HideDrafts = true
	m, err := New(zappr, "org/repo", 0, "", cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !m.hideDrafts {
		t.Fatal("hideDrafts = false, want true")
	}
}

func TestActionRegistryResolvesCustomAliases(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{
		Operation: "comment", Keys: []string{"H"}, Commands: []string{"hello"}, Comment: "hello world",
	}

	registry, err := newActionRegistry(cfg.Actions)
	if err != nil {
		t.Fatalf("newActionRegistry: %v", err)
	}
	byKey, ok := registry.actionForKey(actionContextNormal, "H")
	if !ok || byKey.ID != "hello" {
		t.Fatalf("actionForKey(H) = %#v, %v; want hello, true", byKey, ok)
	}
	byCommand, ok := registry.exactCommand("hello")
	if !ok || byCommand.ID != byKey.ID {
		t.Fatalf("exactCommand(hello) = %#v, %v; want hello, true", byCommand, ok)
	}
}

func TestActionRegistryGenericActions(t *testing.T) {
	configured := config.DefaultActions()
	confirm := false
	configured["deploy"] = config.ActionConfig{
		Operation: "comment", Comment: "deploy preview", Commands: []string{"deploy"}, Confirm: &confirm,
	}
	configured["approve-now"] = config.ActionConfig{
		Operation: "approve", Keys: []string{"A"}, Confirm: &confirm,
		Description: "Approve selected PR without confirmation",
	}

	registry, err := newActionRegistry(configured)
	if err != nil {
		t.Fatal(err)
	}
	comment, ok := registry.exactCommand("deploy")
	if !ok || comment.Operation != "comment" || comment.Comment != "deploy preview" || comment.Confirmation != confirmationNone {
		t.Fatalf(":deploy = %#v, %v", comment, ok)
	}
	approve, ok := registry.actionForKey(actionContextNormal, "A")
	if !ok || approve.Operation != "approve" || approve.Label != "Approve selected PR without confirmation" {
		t.Fatalf("A = %#v, %v", approve, ok)
	}
	for _, id := range []string{"approve-with-confirmation", "approve-immediately", "write-comment"} {
		if _, ok := registry.actionByID(id); ok {
			t.Errorf("removed action %q is registered", id)
		}
	}
}

func TestGenericActionDescriptions(t *testing.T) {
	for _, test := range []struct {
		action tuiAction
		want   string
	}{
		{tuiAction{Operation: "comment"}, "Write a comment on PR."},
		{tuiAction{Operation: "comment", Comment: "hello", Confirmation: confirmationNone}, `comment "hello"`},
		{tuiAction{Operation: "approve", Confirmation: confirmationMandatory}, "Approve PR. Confirmation required."},
		{tuiAction{Operation: "approve", Label: "Use this", Confirmation: confirmationMandatory}, "Use this"},
	} {
		if got := actionDisplayLabel(test.action); got != test.want {
			t.Errorf("actionDisplayLabel(%#v) = %q, want %q", test.action, got, test.want)
		}
	}
	confirmed := false
	cfg := config.Default()
	cfg.Actions["deploy"] = config.ActionConfig{Operation: "comment", Comment: "hello", Commands: []string{"deploy"}, Confirm: &confirmed}
	cfg.Actions["approve-now"] = config.ActionConfig{Operation: "approve", Commands: []string{"approve-now"}, Confirm: &confirmed, Description: "Use this"}
	m, _ := configuredModel(t, cfg, true)
	m.width = 100
	m.height = 40
	m.mode = ModeCommand
	panel := stripANSI(m.commandPanel())
	for _, want := range []string{`comment "hello"`, "Use this"} {
		if !strings.Contains(panel, want) {
			t.Errorf("palette is missing generated label %q: %q", want, panel)
		}
	}
}

func TestCommandPaletteUsesConciseRequestChangesLabel(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width = 60
	m.height = 40
	m.mode = ModeCommand
	m.commandInput = "block"

	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, ":block  block PR merge [?]") {
		t.Fatalf("palette = %q, want concise block command label", panel)
	}
}

func TestActionRegistryFixedBindings(t *testing.T) {
	registry, err := newActionRegistry(config.DefaultActions())
	if err != nil {
		t.Fatal(err)
	}
	if action, ok := registry.actionForKey(actionContextNormal, "down"); !ok || action.ID != "move-down" {
		t.Fatalf("down = %#v, %v", action, ok)
	}
	if action, ok := registry.actionForKey(actionContextNormal, "tab"); !ok || action.ID != "focus-next" {
		t.Fatalf("tab = %#v, %v", action, ok)
	}
	for _, id := range []string{"next-file", "prev-file"} {
		if _, ok := registry.actionByID(id); ok {
			t.Errorf("removed action %q is registered", id)
		}
	}
}

func TestActionRegistryIgnoresConfiguredFixedAction(t *testing.T) {
	configured := config.DefaultActions()
	configured["move-down"] = config.ActionConfig{Keys: []string{"M"}}

	registry, err := newActionRegistry(configured)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.actionForKey(actionContextNormal, "M"); ok {
		t.Fatal("configured fixed action key M must not be bound")
	}
	if action, ok := registry.actionForKey(actionContextNormal, "down"); !ok || action.ID != "move-down" {
		t.Fatalf("down = %#v, %v; want move-down, true", action, ok)
	}
}

func TestActionRegistryUsesConfiguredAliases(t *testing.T) {
	configured := config.DefaultActions()
	configured["refresh-inbox"] = config.ActionConfig{Keys: []string{"F"}}

	registry, err := newActionRegistry(configured)
	if err != nil {
		t.Fatal(err)
	}
	if action, ok := registry.actionForKey(actionContextNormal, "F"); !ok || action.ID != "refresh-inbox" {
		t.Fatalf("F = %#v, %v", action, ok)
	}
}

func TestActionRegistryRejectsNormalKeyCollision(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["refresh-inbox"] = config.ActionConfig{Keys: []string{"H"}}
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello world"}

	_, err := newActionRegistry(cfg.Actions)
	if err == nil || !strings.Contains(err.Error(), "refresh-inbox") || !strings.Contains(err.Error(), "hello") {
		t.Fatalf("newActionRegistry error = %v, want conflicting action IDs", err)
	}
}

func TestActionRegistryRejectsCommandCollisionIgnoringCase(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Commands: []string{"AI"}, Comment: "hello world"}

	registry, err := newActionRegistry(cfg.Actions)
	if err != nil {
		t.Fatalf("newActionRegistry: %v", err)
	}
	if action, ok := registry.exactCommand("ai"); !ok || action.ID != "hello" {
		t.Fatalf(":ai = %#v, %v; want hello, true", action, ok)
	}
}

func TestActionRegistryIgnoresConfiguredTextEntryControl(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["command-cancel"] = config.ActionConfig{Keys: []string{"enter"}}

	registry, err := newActionRegistry(cfg.Actions)
	if err != nil {
		t.Fatal(err)
	}
	if action, ok := registry.actionForKey(actionContextCommand, "enter"); !ok || action.ID != "command-submit" {
		t.Fatalf("command enter = %#v, %v; want command-submit, true", action, ok)
	}
}

func TestActionRegistryAllowsKeysInDifferentContexts(t *testing.T) {
	cfg := config.Default()

	registry, err := newActionRegistry(cfg.Actions)
	if err != nil {
		t.Fatalf("newActionRegistry: %v", err)
	}
	if action, ok := registry.actionForKey(actionContextNormal, "down"); !ok || action.ID != "move-down" {
		t.Fatalf("normal down = %#v, %v; want move-down, true", action, ok)
	}
	if action, ok := registry.actionForKey(actionContextSettings, "j"); !ok || action.ID != "settings-next" {
		t.Fatalf("settings j = %#v, %v; want settings-next, true", action, ok)
	}
}

func TestGenericActionsDispatchByOperation(t *testing.T) {
	cfg := config.Default()
	confirmed := false
	cfg.Actions["approve"] = config.ActionConfig{Operation: "approve", Keys: []string{"Z"}, Commands: []string{"approve-confirmed"}}
	cfg.Actions["approve-now"] = config.ActionConfig{Operation: "approve", Keys: []string{"I"}, Commands: []string{"approve-immediate"}, Confirm: &confirmed}
	cfg.Actions["static-comment"] = config.ActionConfig{Operation: "comment", Keys: []string{"S"}, Commands: []string{"static-comment"}, Comment: "hello world"}
	cfg.Actions["comment"] = config.ActionConfig{Operation: "comment", Keys: []string{"W"}, Commands: []string{"editor-comment"}}
	m, provider := configuredModel(t, cfg, true)

	// Confirmed approval uses the fixed approval modal and its configured key.
	m = updateKey(m, "Z")
	assertMode(t, m, ModeConfirmApprove)
	updateKey(m, "y")
	if provider.approvals != 1 {
		t.Fatalf("approvals = %d, want 1", provider.approvals)
	}

	// Immediate approval dispatches from its command alias.
	m, provider = configuredModel(t, cfg, true)
	m = openCommandAndType(m, "approve-immediate")
	m = updateKey(m, "enter")
	if provider.approvals != 1 {
		t.Fatalf("approvals = %d, want 1", provider.approvals)
	}

	// Static and editor comments both dispatch from generic aliases.
	m = openCommandAndType(m, "static-comment")
	m = updateKey(m, "enter")
	assertMode(t, m, ModeConfirmCommand)
	m = updateKey(m, "y")
	assertCommentBody(t, provider, "hello world")
	m.comment = "stale draft"
	m = updateKey(m, "W")
	assertMode(t, m, ModeComment)
	if m.comment != "" {
		t.Fatalf("comment = %q, want cleared draft", m.comment)
	}
	m = updateKey(m, "esc")
	assertMode(t, m, ModeDetail)
	if len(provider.comments) != 1 {
		t.Fatalf("comments = %#v, want static comment only", provider.comments)
	}
	m = openCommandAndType(m, "editor-comment")
	m = updateKey(m, "enter")
	m = updateKey(m, "o")
	m = updateKey(m, "k")
	m = updateKey(m, "enter")
	if got := strings.Join(provider.comments, ","); got != "hello world,ok" {
		t.Fatalf("comments = %q, want hello world,ok", got)
	}
}

func TestGenericApprovalCancellation(t *testing.T) {
	cfg := config.Default()
	confirmed := false
	cfg.Actions["approve"] = config.ActionConfig{Operation: "approve", Keys: []string{"A"}}
	cfg.Actions["approve-now"] = config.ActionConfig{Operation: "approve", Confirm: &confirmed}
	m, provider := configuredModel(t, cfg, true)

	m = updateKey(m, "A")
	m = updateKey(m, "esc")
	assertMode(t, m, ModeDetail)
	if provider.approvals != 0 {
		t.Fatalf("approvals = %d, want 0 after cancellation", provider.approvals)
	}
}

func fullscreenDiffModel(t *testing.T, cfg config.Config) (Model, *commentRecordingGitHub) {
	t.Helper()
	m, provider := configuredModel(t, cfg, true)
	// Below minMediumWidth so the diff really is full-screen, not just a pane.
	m.width = 60
	m.height = 40
	m.resizeViewports()
	m.diffEnabled = true
	m.rawDiff = "diff --git a/a b/a"
	m.diff = strings.Repeat("diff line "+strings.Repeat("x", 300)+"\n", 200)
	m.diffVP.SetContent(m.diff)
	m.mode = ModeDiff
	m.focus = FocusDiff
	return m, provider
}

func TestFullscreenDiffIgnoresMutatingNormalActions(t *testing.T) {
	cfg := config.Default()
	confirm := false
	cfg.Actions["approve"] = config.ActionConfig{Operation: "approve", Keys: []string{"Z"}, Confirm: &confirm}
	cfg.Actions["comment"] = config.ActionConfig{Operation: "comment", Keys: []string{"W"}}
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello", Confirm: &confirm}
	m, provider := fullscreenDiffModel(t, cfg)

	// Generic actions remain unreachable while the diff is full-screen.
	for _, key := range []string{"Z", "W", "H"} {
		m = updateKey(m, key)
	}

	if provider.approvals != 0 {
		t.Errorf("approvals = %d, want 0 in fullscreen diff", provider.approvals)
	}
	if len(provider.comments) != 0 {
		t.Errorf("comments = %#v, want none in fullscreen diff", provider.comments)
	}
	if m.mode != ModeDiff {
		t.Errorf("mode = %v, want ModeDiff to be preserved", m.mode)
	}
}

func TestFullscreenDiffKeepsScrollingAndNavigation(t *testing.T) {
	cfg := config.Default()

	m, _ := fullscreenDiffModel(t, cfg)
	m = updateKey(m, "down")
	if m.diffVP.YOffset() == 0 {
		t.Error("down did not scroll diff down in fullscreen diff")
	}
	m = updateKey(m, "up")
	if m.diffVP.YOffset() != 0 {
		t.Errorf("up did not scroll diff up, YOffset = %d", m.diffVP.YOffset())
	}

	m, _ = fullscreenDiffModel(t, cfg)
	m = updateKey(m, "G")
	bottom := m.diffVP.YOffset()
	if bottom == 0 {
		t.Error("G did not jump to bottom in fullscreen diff")
	}
	m = updateKey(m, "g")
	if m.diffVP.YOffset() != 0 {
		t.Errorf("g did not jump to top, YOffset = %d", m.diffVP.YOffset())
	}

	m, _ = fullscreenDiffModel(t, cfg)
	m = updateKey(m, "pgdown")
	if m.diffVP.YOffset() == 0 {
		t.Error("pgdown did not page down in fullscreen diff")
	}
	m = updateKey(m, "pgup")
	if m.diffVP.YOffset() != 0 {
		t.Errorf("pgup did not page up, YOffset = %d", m.diffVP.YOffset())
	}

	m, _ = fullscreenDiffModel(t, cfg)
	m = updateKey(m, "right")
	if m.diffXOffset == 0 {
		t.Error("right did not pan diff in fullscreen diff")
	}
	m = updateKey(m, "left")
	if m.diffXOffset != 0 {
		t.Errorf("left did not pan back, diffXOffset = %d", m.diffXOffset)
	}
}

func TestFullscreenDiffCloseStillWorks(t *testing.T) {
	m, _ := fullscreenDiffModel(t, config.Default())
	m = updateKey(m, "esc")
	if m.mode != ModeDetail {
		t.Fatalf("mode = %v, want ModeDetail after diff-close", m.mode)
	}
}

// paneDiffModel builds a layout wide enough that the diff is only one of three
// visible panes, with ModeDiff set the way a diff-pane click sets it.
func paneDiffModel(t *testing.T, cfg config.Config, width int) (Model, *commentRecordingGitHub) {
	t.Helper()
	m, provider := configuredModel(t, cfg, true)
	m.width = width
	m.height = 40
	m.resizeViewports()
	m.diffEnabled = true
	m.rawDiff = "diff --git a/a b/a"
	m.diff = strings.Repeat("diff line\n", 200)
	m.diffVP.SetContent(m.diff)
	m.mode = ModeDiff
	m.focus = FocusDiff
	return m, provider
}

func TestDiffPaneClickKeepsNormalKeysAlive(t *testing.T) {
	for _, width := range []int{120, 80} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			cfg := config.Default()
			confirm := false
			cfg.Actions["approve"] = config.ActionConfig{Operation: "approve", Keys: []string{"A"}}
			cfg.Actions["approve-now"] = config.ActionConfig{Operation: "approve", Confirm: &confirm}
			cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello", Confirm: &confirm}
			cfg.Actions["comment"] = config.ActionConfig{Operation: "comment", Keys: []string{"W"}}
			m, provider := paneDiffModel(t, cfg, width)

			// Summary-mode switching via "2".
			m2 := updateKey(m, "2")
			if m2.summaryMode != SummaryModeCommits {
				t.Errorf("summaryMode = %v, want SummaryModeCommits after \"2\"", m2.summaryMode)
			}

			// Command palette opening via ":".
			m3 := updateKey(m, ":")
			if m3.mode != ModeCommand {
				t.Errorf("mode = %v, want ModeCommand after \":\"", m3.mode)
			}

			// Focus cycling via "tab".
			m4 := updateKey(m, "tab")
			if m4.focus == FocusDiff {
				t.Error("tab did not change focus away from diff pane")
			}

			// Generic approval confirmation via its configured key.
			m5 := updateKey(m, "A")
			if m5.mode != ModeConfirmApprove {
				t.Errorf("mode = %v, want ModeConfirmApprove after \"A\"", m5.mode)
			}

			// Generic comment composition via an empty comment action.
			m6 := updateKey(m, "W")
			if m6.mode != ModeComment {
				t.Errorf("mode = %v, want ModeComment after \"W\"", m6.mode)
			}

			// A custom unconfirmed comment action is reachable in a pane layout.
			updateKey(m, "H")
			if len(provider.comments) != 1 || provider.comments[0] != "hello" {
				t.Errorf("comments = %#v, want custom action to run in pane layout", provider.comments)
			}
		})
	}
}

func TestConfiguredActionSupportsCommandOnlyAndKeyOnly(t *testing.T) {
	cfg := config.Default()
	confirm := false
	cfg.Actions["command-comment"] = config.ActionConfig{Operation: "comment", Commands: []string{"comment-only"}, Comment: "command", Confirm: &confirm}
	cfg.Actions["key-comment"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "key", Confirm: &confirm}
	m, provider := configuredModel(t, cfg, true)

	m = openCommandAndType(m, "comment-only")
	m = updateKey(m, "enter")
	updateKey(m, "H")

	if got := strings.Join(provider.comments, ","); got != "command,key" {
		t.Fatalf("comments = %q, want command,key", got)
	}
}

func TestConfiguredActionWithoutSelectedPRShowsStatus(t *testing.T) {
	cfg := config.Default()
	confirm := false
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello world", Confirm: &confirm}
	m, provider := configuredModel(t, cfg, false)

	m = updateKey(m, "H")

	if !m.statusActive || m.statusText != "no PR selected" {
		t.Fatalf("status = active:%v text:%q, want active no PR selected", m.statusActive, m.statusText)
	}
	if len(provider.comments) != 0 {
		t.Fatalf("comments = %#v, want none", provider.comments)
	}
}

func TestSummaryTitleUsesFixedAliases(t *testing.T) {
	cfg := config.Default()
	m, _ := configuredModel(t, cfg, true)
	m.summaryMode = SummaryModeFiles

	title := stripANSI(m.summaryTitle())
	if want := "Summary [1 files] [2] [3]"; title != want {
		t.Fatalf("summary title = %q, want %q", title, want)
	}
}

func TestCommandPaletteShowsMatchedAlias(t *testing.T) {
	cfg := config.Default()
	confirm := false
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Commands: []string{"alpha", "zulu"}, Comment: "hi", Confirm: &confirm}
	m, _ := configuredModel(t, cfg, true)
	m.width = 100
	m.height = 40

	m = openCommandAndType(m, "zul")
	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, ":zulu") {
		t.Errorf("palette = %q, want matched alias :zulu", panel)
	}
	if strings.Contains(panel, ":alpha") {
		t.Errorf("palette = %q, should not show unmatched alias :alpha", panel)
	}
}

func TestCommandPaletteConfirmsMatchedAlias(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Commands: []string{"alpha", "zulu"}, Comment: "hi"}
	m, _ := configuredModel(t, cfg, true)
	m.width = 100
	m.height = 40

	// Prefix match resolved via cursor selection.
	m = openCommandAndType(m, "zul")
	m = pressSpecial(m, tea.KeyEnter)
	if m.mode != ModeConfirmCommand {
		t.Fatalf("mode = %v, want ModeConfirmCommand", m.mode)
	}
	if panel := stripANSI(m.commandPanel()); !strings.Contains(panel, `Comment "hi" on #1?`) || strings.Contains(panel, "org/repo") || strings.Contains(panel, "Run ") {
		t.Errorf("confirmation = %q, want action description", panel)
	}
}

func TestCommandPaletteConfirmsExactAlias(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Commands: []string{"alpha", "zulu"}, Comment: "hi"}
	m, _ := configuredModel(t, cfg, true)
	m.width = 100
	m.height = 40

	m = openCommandAndType(m, "zulu")
	m = pressSpecial(m, tea.KeyEnter)
	if panel := stripANSI(m.commandPanel()); !strings.Contains(panel, `Comment "hi" on #1?`) || strings.Contains(panel, "org/repo") || strings.Contains(panel, "Run ") {
		t.Errorf("confirmation = %q, want action description", panel)
	}
}

func TestCommandPaletteMatchesAliasNotDescription(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["workflow-plan"] = config.ActionConfig{Operation: "comment", Commands: []string{"ap"}, Comment: "workflow plan"}
	cfg.Actions["workflow-apply"] = config.ActionConfig{Operation: "comment", Commands: []string{"aa"}, Comment: "workflow apply"}
	m, _ := configuredModel(t, cfg, true)
	m.width = 100
	m.height = 40

	// Typing the "ap" alias must match workflow-plan only. It must not also
	// match workflow-apply just because its description contains "ap".
	m = openCommandAndType(m, "ap")
	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, `:ap  comment "workflow plan"`) {
		t.Fatalf("palette = %q, want :ap match for workflow-plan", panel)
	}
	if strings.Contains(panel, ":aa") {
		t.Fatalf("palette = %q, should not match workflow-apply via description", panel)
	}
	m = pressSpecial(m, tea.KeyEnter)
	if m.mode != ModeConfirmCommand {
		t.Fatalf("mode = %v, want ModeConfirmCommand", m.mode)
	}
}

func TestCommandPaletteUsesShortUpdateLabel(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width = 100
	m.height = 40

	m = openCommandAndType(m, "update")
	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, ":update  update branch [?]") || strings.Contains(panel, "base branch") {
		t.Fatalf("palette = %q", panel)
	}
}

func TestConfiguredActionIsShownInHelp(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Commands: []string{"hello"}, Comment: "hello world"}
	m, _ := configuredModel(t, cfg, true)

	panel := stripANSI(m.helpPanel())
	for _, want := range []string{"H", `comment "hello world"`} {
		if !strings.Contains(panel, want) {
			t.Fatalf("help = %q, missing %q", panel, want)
		}
	}
	if strings.Contains(panel, ":hello") || strings.Contains(panel, "Command palette") {
		t.Fatalf("help = %q, should omit commands", panel)
	}
}

func TestHelpPanelShowsCuratedShortcuts(t *testing.T) {
	model, _ := configuredModel(t, config.Default(), true)
	panel := stripANSI(model.helpPanel())

	for _, want := range []string{"Navigate", "↑/↓", "tab/shift+tab", "g/G", "pgdown/space", "Review", "1/2/3", "←/→", "next/previous file", "Actions", "open PR"} {
		if !strings.Contains(panel, want) {
			t.Errorf("help = %q, missing %q", panel, want)
		}
	}
}

func TestHelpSearchFiltersAndEscCloses(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width = 80
	m.height = 20
	m = updateKey(m, "?")
	if m.mode != ModeHelp {
		t.Fatalf("mode = %v, want ModeHelp", m.mode)
	}
	for _, key := range "open" {
		m = updateKey(m, string(key))
	}
	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "open PR") || strings.Contains(view, "Command palette") {
		t.Fatalf("help = %q", view)
	}
	m = updateKey(m, "esc")
	if m.mode == ModeHelp {
		t.Fatal("esc should close help")
	}
}

func TestHelpFitsScreenAndScrolls(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	m.width = 80
	m.height = 30
	m = updateKey(m, "?")
	view := stripANSI(m.renderHelpModal())
	if lines := len(strings.Split(strings.TrimRight(view, "\n"), "\n")); lines > 10 {
		t.Fatalf("help has %d lines, want at most 10", lines)
	}
	if !strings.Contains(view, "│") {
		t.Fatalf("help = %q, want scrollbar", view)
	}
	for _, line := range strings.Split(m.View().Content, "\n") {
		if lipgloss.Width(stripANSI(line)) > m.width {
			t.Fatalf("help line exceeds width: %q", line)
		}
	}
	m = updateKey(m, "down")
	if m.helpVP.YOffset() == 0 {
		t.Fatal("down should scroll help")
	}
}

func TestHelpListsBuiltInActionsOnce(t *testing.T) {
	m, _ := configuredModel(t, config.Default(), true)
	panel := stripANSI(m.helpPanel())
	for _, duplicate := range []string{"Approve PR. Confirmation required.", "Approve PR. No confirmation.", "Write a comment on PR."} {
		if strings.Contains(panel, duplicate) {
			t.Fatalf("help = %q, duplicate action %q", panel, duplicate)
		}
	}
}

func TestHelpPanelUsesResponsiveColumns(t *testing.T) {
	model, _ := configuredModel(t, config.Default(), true)
	model.width = 100
	wide := stripANSI(model.helpPanel())
	if !strings.Contains(wide, "↑/↓") {
		t.Fatalf("wide help = %q, want navigation", wide)
	}

	model.width = 50
	narrow := stripANSI(model.helpPanel())
	for _, line := range strings.Split(narrow, "\n") {
		if lipgloss.Width(line) > 40 {
			t.Fatalf("narrow help line exceeds content width: %q", line)
		}
	}
}

func TestPaletteOmitsKeyOnlyActions(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello world"}
	m, _ := configuredModel(t, cfg, true)
	m.mode = ModeCommand

	if panel := stripANSI(m.commandPanel()); strings.Contains(panel, "hello world") || strings.Contains(panel, ": ") {
		t.Fatalf("palette = %q, should omit key-only actions", panel)
	}
}

func TestKeyOnlyActionConfirmation(t *testing.T) {
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello"}
	m, _ := configuredModel(t, cfg, true)
	m.width = 80
	m = updateKey(m, "H")

	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, `Comment "hello" on #1?`) || strings.Contains(panel, "org/repo") || strings.Contains(panel, "Run ") {
		t.Fatalf("confirmation = %q", panel)
	}
}

func TestCustomCommentConfirmationEscapesWithoutTruncatingPreview(t *testing.T) {
	cfg := config.Default()
	comment := "first line\n" + strings.Repeat("long ", 40)
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: comment}
	m, _ := configuredModel(t, cfg, true)
	m.width = 80
	m = updateKey(m, "H")

	panel := stripANSI(m.commandPanel())
	if !strings.Contains(panel, `Comment "first line\n`+strings.Repeat("long ", 40)+`" on #1?`) || strings.Contains(panel, "org/repo") {
		t.Fatalf("confirmation preview = %q", panel)
	}
}

func TestModalHintsUseFixedActions(t *testing.T) {
	cfg := config.Default()
	m, _ := configuredModel(t, cfg, true)

	if panel := stripANSI(m.commentPanel()); !strings.Contains(panel, "enter submit  esc cancel") {
		t.Fatalf("comment hint = %q", panel)
	}
	m.pendingAction, _ = m.actions.actionByID("hello")
	m.modalTarget = m.intentForPR(m.prs[0])
	m.mode = ModeConfirmCommand
	if panel := stripANSI(m.commandPanel()); !strings.Contains(panel, "y/enter confirm  esc/n cancel") {
		t.Fatalf("confirmation hint = %q", panel)
	}
	if view := stripANSI(m.settingsView()); !strings.Contains(view, "esc/f back  q/ctrl+c quit") {
		t.Fatalf("settings hint = %q", view)
	}
}

func TestRemainingModalAndFallbackHintsUseFixedActions(t *testing.T) {
	cfg := config.Default()
	m, _ := configuredModel(t, cfg, true)

	if panel := stripANSI(m.approvePanel()); !strings.Contains(panel, "y approve  esc/n cancel") {
		t.Fatalf("approve hint = %q", panel)
	}
	if view := stripANSI(m.approveView()); !strings.Contains(view, "y to approve") || !strings.Contains(view, "esc/n to cancel") {
		t.Fatalf("approve fallback = %q", view)
	}
	if view := stripANSI(m.commentView()); !strings.Contains(view, "enter submit  esc cancel") {
		t.Fatalf("comment fallback = %q", view)
	}
	m.mode = ModeCommand
	if panel := stripANSI(m.commandPanel()); !strings.Contains(panel, "enter execute  esc cancel") {
		t.Fatalf("command hint = %q", panel)
	}
	if view := stripANSI(m.commandView()); !strings.Contains(view, "enter execute  esc cancel") {
		t.Fatalf("command fallback = %q", view)
	}
	if panel := stripANSI(m.settingsPanel()); !strings.Contains(panel, "j/down/k/up select") || !strings.Contains(panel, "esc/f close") {
		t.Fatalf("settings hint = %q", panel)
	}
	if panel := stripANSI(m.colorschemePanel()); !strings.Contains(panel, "j/down/k/up move") || !strings.Contains(panel, "esc/q cancel") {
		t.Fatalf("colorscheme hint = %q", panel)
	}
}

func TestSettingsSavePreservesActions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	cfg := config.Default()
	cfg.Actions["hello"] = config.ActionConfig{Operation: "comment", Keys: []string{"H"}, Comment: "hello world"}
	m, _ := configuredModel(t, cfg, true)
	m.settingsCursor = 1
	if cmd := m.cycleSortMode(); cmd != nil {
		cmd()
	}
	m.mode = ModeColorscheme
	m.colorschemeIndex = 1
	_, cmd := m.handleColorschemeKey("enter")
	if cmd == nil {
		t.Fatal("confirming a theme should return a save command")
	}
	for _, command := range cmd().(tea.BatchMsg) {
		command()
	}

	got, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if got.Sort != app.SortUpdated.String() || got.Actions["hello"].Comment != "hello world" {
		t.Fatalf("saved config = %#v, want sort and hello action", got)
	}
}

func TestHeaderUsesFixedActions(t *testing.T) {
	cfg := config.Default()
	m, _ := configuredModel(t, cfg, true)
	m.width = 100

	header := stripANSI(m.headerView())
	if !strings.Contains(header, "? help") || !strings.Contains(header, "q/ctrl+c quit") {
		t.Fatalf("header = %q", header)
	}
}

func TestShiftCCopiesPRURL(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number: 1,
		Repo:   "org/repo",
		URL:    "https://github.com/org/repo/pull/1",
	}}, 0)
	m.focus = FocusInbox

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'C', Text: "C"})
	m = next.(Model)

	if cmd == nil {
		t.Fatal("Shift+C should return a command")
	}
	if m.statusActive {
		t.Fatal("Shift+C should not report success before the clipboard finishes")
	}
	next, _ = m.Update(clipboardMsg{})
	m = next.(Model)
	if !m.statusActive {
		t.Fatal("successful clipboard result did not show status")
	}
	if m.statusText != "copied URL" {
		t.Fatalf("statusText = %q, want %q", m.statusText, "copied URL")
	}
}

func TestOKeyOpensPRURLInsteadOfSorting(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", URL: "https://github.com/org/repo/pull/1"}}, 0)
	m.sortMode = app.SortUpdated

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m = next.(Model)

	if cmd == nil {
		t.Fatal("o key should return open-browser command")
	}
	if m.sortMode != app.SortUpdated {
		t.Fatalf("sortMode = %s, want unchanged", m.sortMode)
	}
}

func TestPRURLFallsBackToGitHubURL(t *testing.T) {
	got := prURL(model.PullRequest{Repo: "org/repo", Number: 7})
	if got != "https://github.com/org/repo/pull/7" {
		t.Fatalf("prURL = %q", got)
	}
}

func TestEmptyInboxClearsStaleDiff(t *testing.T) {
	m := minimalModel()
	m.diffEnabled = true
	m.diff = "stale diff"
	m.rawDiff = "stale raw diff"
	m.diffFiles = []diffFile{{Path: "main.go", Body: "stale"}}
	m.renderedFiles = []diffFile{{Path: "main.go", Body: "stale"}}
	m.allPRs = nil
	m.prs = nil

	m.applyPRSettings()

	if m.diff != "" || m.rawDiff != "" || len(m.diffFiles) != 0 || len(m.renderedFiles) != 0 {
		t.Fatalf("diff state not cleared: %#v", m)
	}
	if got := stripANSI(m.diffPanel(80, 10)); !strings.Contains(got, "select PR") {
		t.Fatalf("diffPanel = %q, want select PR", got)
	}
}

func TestFullFileDiffModeRendersSelectedFileContent(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number:     1,
		Repo:       "org/repo",
		HeadRefOID: "abc123",
		Files:      []model.ChangedFile{{Path: "main.go"}},
	}}, 0)
	m.diffEnabled = true
	m.diffMode = DiffModeFile
	m.diffFiles = []diffFile{{Path: "main.go", Body: "diff --git a/main.go b/main.go\n@@ -1,3 +1,3 @@\n line1\n-old line\n+line2\n line3\n"}}
	m.fileContentKey = m.selectedFileContentKey()
	m.fileContent = "line1\nline2\nline3\n"

	content := m.currentDiffContent()
	plain := stripANSI(content)

	if !strings.Contains(plain, " 1 │ line1") || !strings.Contains(plain, "-  │ old line") || !strings.Contains(plain, "+2 │ line2") || !strings.Contains(plain, " 3 │ line3") {
		t.Fatalf("content = %q, want full file with added and removed line markers", content)
	}
	if strings.Contains(plain, "-2 │") {
		t.Fatalf("deleted line should not render a second line-number column: %q", content)
	}
}

func TestInboxMarksDraftPRs(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Title: "work", Author: "alice", Draft: true}}, 0)

	view := stripANSI(m.inboxPanel(80, 10))
	lines := strings.Split(view, "\n")

	if strings.Contains(lines[0], "draft") {
		t.Fatal("draft marker must not be on the title line")
	}
	if !strings.Contains(lines[1], "draft") {
		t.Fatalf("draft pill missing from metadata row: %q", view)
	}
}

func TestInboxReservesStateBadges(t *testing.T) {
	for _, width := range []int{18, 30, 80} {
		for _, selected := range []int{0, 1} {
			m := modelWithPRs([]model.PullRequest{{Number: 1, Title: strings.Repeat("界", 80), Author: "alice", Draft: true, AutoMerge: true}, {Number: 2, Title: "ordinary"}}, selected)
			m.cfg.Pills = "square"
			view := stripANSI(m.inboxPanel(width, 10))
			lines := strings.Split(view, "\n")
			if strings.Contains(lines[0], "draft") || strings.Contains(lines[0], "auto") {
				t.Fatalf("badges on title row at width %d: %q", width, lines[0])
			}
			if width == 80 && (!strings.Contains(lines[1], " draft ") || !strings.Contains(lines[1], " auto ")) {
				t.Fatalf("badges lost at width %d: %q", width, lines[1])
			}
			for _, line := range lines {
				if lipgloss.Width(line) > width-paneHFrame {
					t.Fatalf("line exceeds pane width: %q", line)
				}
			}
		}
	}
}

func TestToggleActionsReflectCurrentState(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m := modelWithPRs([]model.PullRequest{{Number: 1, Draft: enabled, AutoMerge: enabled}}, 0)
		m.width = 120
		m = pressKey(m, ":")
		m.commandInput = "draft"
		want := "Mark as draft"
		if enabled {
			want = "Mark ready for review"
		}
		if view := stripANSI(m.commandPanel()); !strings.Contains(view, want) {
			t.Fatalf("draft command: %q, want %q", view, want)
		}
		m.commandInput = "automerge"
		want = "Enable auto-merge"
		if enabled {
			want = "Disable auto-merge"
		}
		if view := stripANSI(m.commandPanel()); !strings.Contains(view, want) {
			t.Fatalf("auto-merge command: %q, want %q", view, want)
		}
		action, ok := m.actions.exactCommand("automerge")
		if !ok {
			t.Fatal("automerge command missing")
		}
		next, cmd := m.triggerAction(action)
		got := next.(Model)
		if !enabled {
			if got.mode != ModeConfirmCommand || cmd != nil {
				t.Fatal("enabling must require confirmation before remote action")
			}
			if view := stripANSI(got.commandPanel()); !strings.Contains(view, "may merge immediately") {
				t.Fatalf("missing immediate-merge warning: %q", view)
			}
		} else if got.mode == ModeConfirmCommand || cmd == nil {
			t.Fatal("disabling should run directly")
		}
	}
}

func TestToggleCommandsRefreshAuthoritativeState(t *testing.T) {
	for _, id := range []string{"toggle-draft", "toggle-automerge"} {
		for _, enabled := range []bool{false, true} {
			for _, failed := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%v/error=%v", id, enabled, failed), func(t *testing.T) {
					pr := model.PullRequest{Repo: "org/repo", Number: 1, Draft: enabled, AutoMerge: enabled}
					// Keep server state unchanged to prove there is no optimistic toggle.
					provider := &commentRecordingGitHub{listedPRs: []model.PullRequest{pr}}
					if failed {
						provider.actionErr = errors.New("GitHub refused action")
					}
					application := app.New(provider, cache.NewMemoryStore())
					m := modelWithPRs([]model.PullRequest{pr}, 0)
					m.app = application
					m.repo = pr.Repo
					owner := m.startStatus("toggling…")
					cmd := toggleDraftCmd(application, pr, owner, 0)
					if id == "toggle-automerge" {
						cmd = toggleAutoMergeCmd(application, pr, owner, 0)
					}
					msg := cmd().(actionMsg)
					calls := provider.drafts
					if id == "toggle-automerge" {
						calls = provider.autoMerge
					}
					if len(calls) != 1 || calls[0] != !enabled {
						t.Fatalf("toggle calls = %v", calls)
					}
					if (msg.err != nil) != failed {
						t.Fatalf("action error = %v", msg.err)
					}
					next, followup := m.Update(msg)
					got := next.(Model)
					if got.prs[0].AutoMerge != enabled || got.prs[0].Draft != enabled {
						t.Fatal("action changed badges before refresh")
					}
					if failed {
						if !strings.Contains(got.error, "GitHub refused action") {
							t.Fatalf("error not surfaced: %q", got.error)
						}
						return
					}
					if followup == nil {
						t.Fatal("successful action did not refresh")
					}
					batch := followup().(tea.BatchMsg)
					var didRefresh bool
					for _, command := range batch {
						if refreshedMsg, ok := command().(refreshMsg); ok {
							didRefresh = true
							next, _ = got.Update(refreshedMsg)
							got = next.(Model)
						}
					}
					if !didRefresh {
						t.Fatal("refresh command missing")
					}
					if got.prs[0].AutoMerge != pr.AutoMerge || got.prs[0].Draft != pr.Draft {
						t.Fatal("badges do not match GitHub")
					}
				})
			}
		}
	}
}

func TestAutoMergeConfirmationKeepsTargetAndIntent(t *testing.T) {
	for _, scenario := range []string{"selection changed", "state changed", "target removed"} {
		t.Run(scenario, func(t *testing.T) {
			provider := &commentRecordingGitHub{}
			m := minimalModel()
			m.app = app.New(provider, cache.NewMemoryStore())
			m.prevMode = ModeInbox
			action, _ := m.actions.exactCommand("automerge")
			next, _ := m.triggerAction(action)
			m = next.(Model)
			switch scenario {
			case "selection changed":
				m.prs = append(m.prs, model.PullRequest{Repo: "org/repo", Number: 2})
				m.selected = 1
			case "state changed":
				m.prs[0].AutoMerge = true
			case "target removed":
				m.prs = []model.PullRequest{{Repo: "org/repo", Number: 2}}
			}
			if view := stripANSI(m.commandPanel()); !strings.Contains(view, "on #1?") {
				t.Fatalf("confirmation target changed: %q", view)
			}
			next, cmd := m.handleConfirmCommandKey("y")
			if scenario == "target removed" {
				if next.(Model).mode == ModeConfirmCommand || len(provider.autoMerge) != 0 {
					t.Fatal("removed target must cancel confirmation")
				}
				return
			}
			if cmd == nil {
				t.Fatal("confirmation did not execute")
			}
			runCmd(cmd)
			if len(provider.autoMerge) != 1 || !provider.autoMerge[0] {
				t.Fatalf("confirmation changed enable intent: %v", provider.autoMerge)
			}
			if provider.autoMergeTargets[0] != "org/repo#1" {
				t.Fatalf("confirmation changed target: %v", provider.autoMergeTargets)
			}
		})
	}
}

func TestAutoMergeConfirmationCanBeCancelled(t *testing.T) {
	m := minimalModel()
	m.prevMode = ModeInbox
	action, _ := m.actions.exactCommand("automerge")
	next, cmd := m.triggerAction(action)
	if cmd != nil {
		t.Fatal("action ran before confirmation")
	}
	next, cmd = next.(Model).handleConfirmCommandKey("esc")
	if cmd != nil || next.(Model).mode != ModeInbox {
		t.Fatal("cancellation should return without action")
	}
}

// minimalModel returns a Model with enough state for key-handling tests,
// without requiring a real *app.App.
func minimalModel() Model {
	actions, err := newActionRegistry(config.DefaultActions())
	if err != nil {
		panic(err)
	}
	m := Model{actions: actions}
	m.prs = []model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "first"},
	}
	m.allPRs = m.prs
	m.selected = 0
	m.mode = ModeInbox
	m.focus = FocusInbox
	m.summaryMode = SummaryModeFiles
	return m
}

func modelWithPRs(prs []model.PullRequest, selected int) Model {
	m := minimalModel()
	m.prs = prs
	m.allPRs = prs
	m.selected = selected
	return m
}

func configuredModel(t *testing.T, cfg config.Config, selected bool) (Model, *commentRecordingGitHub) {
	t.Helper()
	provider := &commentRecordingGitHub{}
	m, err := New(app.New(provider, nil), "org/repo", 0, "", cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.mode = ModeInbox
	m.focus = FocusInbox
	if selected {
		m.prs = []model.PullRequest{{Number: 1, Repo: "org/repo"}}
		m.allPRs = m.prs
	}
	return m, provider
}

func updateKey(m Model, key string) Model {
	next, cmd := m.Update(tea.KeyPressMsg{Text: key})
	if cmd != nil {
		runCmd(cmd)
	}
	return next.(Model)
}

func runCmd(cmd tea.Cmd) {
	if msg := cmd(); msg != nil {
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, command := range batch {
				runCmd(command)
			}
		}
	}
}

func openCommandAndType(m Model, input string) Model {
	m = updateKey(m, ":")
	for _, key := range input {
		m = updateKey(m, string(key))
	}
	return m
}

func assertMode(t *testing.T, m Model, want Mode) {
	t.Helper()
	if m.mode != want {
		t.Fatalf("mode = %v, want %v", m.mode, want)
	}
}

func assertCommentBody(t *testing.T, provider *commentRecordingGitHub, want string) {
	t.Helper()
	if len(provider.comments) != 1 || provider.comments[0] != want {
		t.Fatalf("comments = %#v, want %#v", provider.comments, []string{want})
	}
}

func pressKey(m Model, key string) Model {
	next, _ := m.Update(tea.KeyPressMsg{Text: key})
	return next.(Model)
}

func pressSpecial(m Model, key rune) Model {
	next, _ := m.Update(tea.KeyPressMsg{Code: key})
	return next.(Model)
}

func clickMouse(m Model, x, y int) Model {
	next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return next.(Model)
}

// TestDiffDisabledByDefault verifies diff is off and autoDiffCmd returns nil.
func TestDiffDisabledByDefault(t *testing.T) {
	m := minimalModel()
	if m.diffEnabled {
		t.Fatal("diffEnabled should be false by default")
	}
	if cmd := m.autoDiffCmd(); cmd != nil {
		t.Fatal("autoDiffCmd should return nil when diffEnabled=false")
	}
}

// TestVKeyTogglesDiffOn verifies pressing v enables diff and stays in Summary focus.
func TestVKeyTogglesDiffOn(t *testing.T) {
	m := minimalModel()
	m.width = 200 // wide, so no narrow-path branch
	m = pressKey(m, "v")
	if !m.diffEnabled {
		t.Fatal("diffEnabled should be true after pressing v")
	}
	if m.focus == FocusDiff {
		t.Fatalf("focus should not be FocusDiff after v (diff scrolls from Summary), got %v", m.focus)
	}
}

// TestVKeyTogglesDiffOff verifies a second v press disables diff.
func TestVKeyTogglesDiffOff(t *testing.T) {
	m := minimalModel()
	m.width = 200
	m = pressKey(m, "v") // on
	m = pressKey(m, "v") // off
	if m.diffEnabled {
		t.Fatal("diffEnabled should be false after pressing v twice")
	}
	if m.focus == FocusDiff {
		t.Fatal("focus should not be FocusDiff after diff is turned off")
	}
}

// TestAutoDiffCmdRespectsEnabled verifies autoDiffCmd returns a command when enabled.
func TestAutoDiffCmdRespectsEnabled(t *testing.T) {
	m := minimalModel()
	m.diffEnabled = true
	if cmd := m.autoDiffCmd(); cmd == nil {
		t.Fatal("autoDiffCmd should return a command when diffEnabled=true and diff not yet loaded")
	}
}

// TestAutoDiffCmdDeduplicates verifies autoDiffCmd returns nil when diff already loaded for same PR.
func TestAutoDiffCmdDeduplicates(t *testing.T) {
	m := minimalModel()
	m.diffEnabled = true
	m.diffLoadKey = "org/repo#1"
	if cmd := m.autoDiffCmd(); cmd != nil {
		t.Fatal("autoDiffCmd should return nil when diffLoadKey matches current PR")
	}
}

func TestMouseClickSelectsInboxPR(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "first"},
		{Number: 2, Repo: "org/repo", Title: "second"},
		{Number: 3, Repo: "org/repo", Title: "third"},
	}, 0)
	m.width = 120
	m.height = 30
	m.mode = ModeInbox
	m.focus = FocusInbox
	m.resizeViewports()

	// Wide layout: body starts below the header, pane content starts below the
	// top border. First PR occupies content lines 0-1, separator line 2, second
	// PR starts at content line 3.
	m = clickMouse(m, 2, 6)

	if m.selected != 1 {
		t.Fatalf("selected = %d, want 1", m.selected)
	}
	if m.focus != FocusInbox {
		t.Fatalf("focus = %v, want FocusInbox", m.focus)
	}
	if m.mode != ModeInbox {
		t.Fatalf("mode = %v, want ModeInbox", m.mode)
	}
}

func TestMouseClickInboxSeparatorOnlyFocuses(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "first"},
		{Number: 2, Repo: "org/repo", Title: "second"},
	}, 0)
	m.width = 120
	m.height = 30
	m.mode = ModeDetail
	m.focus = FocusSummary
	m.resizeViewports()

	// Separator after first PR is not selectable.
	// With 3-line layout (2 content + 1 sep): contentY=2 is separator for PR 0.
	// region.y=1, so y=4 → contentY=4-1-1=2, line=2, 2%3=2 → separator.
	m = clickMouse(m, 2, 4)

	if m.selected != 0 {
		t.Fatalf("selected = %d, want unchanged 0", m.selected)
	}
	if m.focus != FocusInbox {
		t.Fatalf("focus = %v, want FocusInbox", m.focus)
	}
	if m.mode != ModeInbox {
		t.Fatalf("mode = %v, want ModeInbox", m.mode)
	}
}

func TestMouseClickSummaryFocusesPane(t *testing.T) {
	m := minimalModel()
	m.width = 120
	m.height = 30
	m.mode = ModeInbox
	m.focus = FocusInbox
	m.resizeViewports()

	// In wide inbox-focused layout, summary pane starts after the tall inbox pane.
	m = clickMouse(m, 2, 24)

	if m.focus != FocusSummary {
		t.Fatalf("focus = %v, want FocusSummary", m.focus)
	}
	if m.mode != ModeDetail {
		t.Fatalf("mode = %v, want ModeDetail", m.mode)
	}
}

// TestRefreshEmptyQueueResetsToInbox verifies that when the last PR is merged or
// closed externally and a refresh returns zero PRs, the UI drops back to the
// Inbox view/focus instead of staying stuck in a detail/diff mode for a PR that
// no longer exists (which made pane clicks appear dead).
func TestRefreshEmptyQueueResetsToInbox(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "last"},
	}, 0)
	m.width = 120
	m.height = 30
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.resizeViewports()

	key := keyForPR(m.prs[0])
	next, _ := m.Update(refreshMsg{id: m.inboxRequestID, updates: []app.PRUpdate{{Key: key, Revision: 1, ClosedRevision: 1, Closed: true}}})
	m = next.(Model)

	if len(m.prs) != 0 {
		t.Fatalf("prs len = %d, want 0", len(m.prs))
	}
	if m.mode != ModeInbox {
		t.Fatalf("mode = %v, want ModeInbox after queue emptied", m.mode)
	}
	if m.focus != FocusInbox {
		t.Fatalf("focus = %v, want FocusInbox after queue emptied", m.focus)
	}
}

func TestRefreshPRUpdatesOnlyMatchingPR(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "first"},
		{Number: 2, Repo: "org/repo", Title: "second"},
	}, 1)
	m.mode = ModeDetail
	m.focus = FocusSummary

	next, _ := m.Update(refreshPRMsg{update: testPRUpdate(model.PullRequest{Number: 2, Repo: "org/repo", Title: "second updated"}, 1)})
	m = next.(Model)

	if len(m.prs) != 2 {
		t.Fatalf("prs len = %d, want 2", len(m.prs))
	}
	titles := map[int]string{}
	for _, pr := range m.prs {
		titles[pr.Number] = pr.Title
	}
	if titles[1] != "first" {
		t.Fatalf("first title = %q, want unchanged", titles[1])
	}
	if titles[2] != "second updated" {
		t.Fatalf("second title = %q, want updated", titles[2])
	}
	if pr, ok := m.current(); !ok || pr.Number != 2 {
		t.Fatalf("current = %#v/%v, want PR #2 preserved", pr, ok)
	}
	if m.mode != ModeDetail || m.focus != FocusSummary {
		t.Fatalf("mode/focus = %v/%v, want detail/summary preserved", m.mode, m.focus)
	}
}

func TestRefreshPRMessageKeepsNewerSameHeadActivity(t *testing.T) {
	newer := model.PullRequest{
		Number: 1, Repo: "org/repo", HeadRefOID: "same", UpdatedAt: time.Now(),
		ReviewActivityLoaded: true,
		ReviewDismissals:     []model.PRReviewDismissal{{ID: "dismissed"}},
	}
	older := newer
	older.UpdatedAt = newer.UpdatedAt.Add(-time.Minute)
	older.ReviewDismissals = nil
	m := modelWithPRs([]model.PullRequest{newer}, 0)
	m.prVersions = map[app.PRKey]prVersion{keyForPR(newer): {revision: 2}}
	next, _ := m.Update(refreshPRMsg{update: testPRUpdate(older, 1)})
	pr, _ := next.(Model).current()
	if len(pr.ReviewDismissals) != 1 {
		t.Fatalf("detail message replaced newer activity: %+v", pr)
	}
}

func TestRefreshPRRemovesClosedPR(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", Title: "first"},
		{Number: 2, Repo: "org/repo", Title: "second"},
	}, 1)
	m.mode = ModeDetail
	m.focus = FocusSummary

	key := keyForPR(m.prs[1])
	next, _ := m.Update(refreshPRMsg{update: app.PRUpdate{Key: key, Revision: 1, ClosedRevision: 1, Closed: true}, err: app.ErrPRNotOpen})
	m = next.(Model)

	if len(m.prs) != 1 || m.prs[0].Number != 1 {
		t.Fatalf("prs = %#v, want only PR #1", m.prs)
	}
	if m.mode != ModeDetail || m.focus != FocusSummary {
		t.Fatalf("mode/focus = %v/%v, want detail/summary preserved", m.mode, m.focus)
	}
}

func TestRefreshPRHeadChangeClearsDiffState(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "first", HeadRefOID: "old"}}, 0)
	m.diffEnabled = true
	m.diff = "old rendered"
	m.rawDiff = "old raw"
	m.diffFiles = []diffFile{{Path: "old.go", Body: "raw"}}
	m.renderedFiles = []diffFile{{Path: "old.go", Body: "rendered"}}
	m.diffMode = DiffModeFile
	m.fileContent = "old content"
	m.fileContentKey = "old-file"
	m.fileIndex = 1
	m.commitIndex = 1
	m.diffLoadKey = "org/repo#1@old"
	m.commitDiffKey = "commit"
	m.renderedCommitDiff = "old commit"
	m.diffXOffset = 5
	m.summaryXOffset = 3
	m.syncDiffVP()

	next, _ := m.Update(refreshPRMsg{update: testPRUpdate(model.PullRequest{Number: 1, Repo: "org/repo", Title: "first", HeadRefOID: "new"}, 1)})
	m = next.(Model)

	if m.diff != "" || m.rawDiff != "" || len(m.diffFiles) != 0 || len(m.renderedFiles) != 0 {
		t.Fatalf("diff state not cleared: diff=%q raw=%q files=%d rendered=%d", m.diff, m.rawDiff, len(m.diffFiles), len(m.renderedFiles))
	}
	if m.fileContent != "" || m.fileContentKey != "" || m.commitDiffKey != "" || m.renderedCommitDiff != "" {
		t.Fatalf("loaded detail state not cleared")
	}
	if m.diffLoadKey != "org/repo#1@new" {
		t.Fatalf("diffLoadKey = %q, want new head fetch key", m.diffLoadKey)
	}
	if m.diffMode != DiffModeHunks || m.fileIndex != 0 || m.commitIndex != 0 || m.diffXOffset != 0 || m.summaryXOffset != 0 {
		t.Fatalf("view indexes not reset")
	}
}

func TestRefreshHeadChangeClearsDiffState(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "first", HeadRefOID: "old"}}, 0)
	m.diffEnabled = true
	m.diff = "old rendered"
	m.rawDiff = "old raw"
	m.diffFiles = []diffFile{{Path: "old.go", Body: "raw"}}
	m.renderedFiles = []diffFile{{Path: "old.go", Body: "rendered"}}
	m.diffMode = DiffModeFile
	m.fileContent = "old content"
	m.fileContentKey = "old-file"
	m.fileIndex = 1
	m.commitIndex = 1
	m.diffLoadKey = "org/repo#1@old"
	m.commitDiffKey = "commit"
	m.renderedCommitDiff = "old commit"
	m.diffXOffset = 5
	m.summaryXOffset = 3
	m.syncDiffVP()

	next, _ := m.Update(refreshMsg{id: m.inboxRequestID, updates: testInboxUpdates(1, model.PullRequest{Number: 1, Repo: "org/repo", Title: "first", HeadRefOID: "new"})})
	m = next.(Model)

	if m.diff != "" || m.rawDiff != "" || len(m.diffFiles) != 0 || len(m.renderedFiles) != 0 {
		t.Fatalf("diff state not cleared: diff=%q raw=%q files=%d rendered=%d", m.diff, m.rawDiff, len(m.diffFiles), len(m.renderedFiles))
	}
	if m.fileContent != "" || m.fileContentKey != "" || m.commitDiffKey != "" || m.renderedCommitDiff != "" {
		t.Fatalf("loaded detail state not cleared")
	}
	if m.diffLoadKey != "org/repo#1@new" {
		t.Fatalf("diffLoadKey = %q, want new head fetch key", m.diffLoadKey)
	}
	if m.diffMode != DiffModeHunks || m.fileIndex != 0 || m.commitIndex != 0 || m.diffXOffset != 0 || m.summaryXOffset != 0 {
		t.Fatalf("view indexes not reset")
	}
}

func TestDiffMsgIgnoresStaleHeadResult(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "first", HeadRefOID: "new"}}, 0)
	m.diffEnabled = true
	m.diffLoadKey = "org/repo#1@new"

	next, _ := m.Update(diffMsg{repo: "org/repo", number: 1, key: "org/repo#1@old", raw: "old raw", rendered: "old rendered"})
	m = next.(Model)

	if m.diff != "" || m.rawDiff != "" {
		t.Fatalf("stale diff applied: diff=%q raw=%q", m.diff, m.rawDiff)
	}
}

func TestTickPollsInboxAndSelectedPR(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "first"}}, 0)
	m.app = app.New(&commentRecordingGitHub{}, cache.NewMemoryStore())
	m.repo = "org/repo"
	m.inboxRefreshing = false

	next, cmd := m.Update(tickMsg{})
	m = next.(Model)

	if cmd == nil {
		t.Fatal("tick should schedule polling commands")
	}
	if !m.inboxRefreshing || m.message != "" || strings.Contains(m.inboxTitle(), "↻") || m.inboxRefreshLabel(timeNow()) != "" {
		t.Fatalf("polling affected the wrong status: inbox=%v header=%q", m.inboxRefreshing, m.message)
	}
	sequence := cmd()
	commands := reflect.ValueOf(sequence)
	if fmt.Sprintf("%T", sequence) != "tea.sequenceMsg" || commands.Len() != 3 {
		t.Fatalf("tick command = %#v, want sequential inbox, selected PR, and next tick", sequence)
	}
}

// TestMouseClickWideLayoutEmptyQueueChangesFocus verifies that in the wide
// 3-pane layout with an empty queue, clicking the Summary and Diff panes still
// moves focus to that pane (focus change only; no PR selection required).
func TestMouseClickWideLayoutEmptyQueueChangesFocus(t *testing.T) {
	m := minimalModel()
	m.prs = nil
	m.allPRs = nil
	m.width = 120
	m.height = 30
	m.mode = ModeInbox
	m.focus = FocusInbox
	m.resizeViewports()

	// Click the summary pane (lower-left in wide inbox-focused layout).
	m = clickMouse(m, 2, 24)
	if m.focus != FocusSummary {
		t.Fatalf("summary click: focus = %v, want FocusSummary", m.focus)
	}

	// Click the diff pane (right column).
	m = clickMouse(m, 90, 5)
	if m.focus != FocusDiff {
		t.Fatalf("diff click: focus = %v, want FocusDiff", m.focus)
	}
}

// TestSplitDiffFilesRaw verifies that splitDiffFiles correctly splits a raw
// unified diff (with "diff --git" markers) into per-file chunks.
func TestSplitDiffFilesRaw(t *testing.T) {
	raw := `diff --git a/foo.go b/foo.go
--- a/foo.go
+++ b/foo.go
@@ -1 +1 @@
-old
+new
diff --git a/bar.go b/bar.go
--- a/bar.go
+++ b/bar.go
@@ -1 +1 @@
-x
+y
`
	files := splitDiffFiles(raw)
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}
	if files[0].Path != "foo.go" {
		t.Errorf("files[0].Path = %q, want %q", files[0].Path, "foo.go")
	}
	if files[1].Path != "bar.go" {
		t.Errorf("files[1].Path = %q, want %q", files[1].Path, "bar.go")
	}
	// Each body must not contain the other file's content.
	if contains(files[0].Body, "bar.go") {
		t.Error("files[0].Body contains bar.go content")
	}
	if contains(files[1].Body, "foo.go") {
		t.Error("files[1].Body contains foo.go content")
	}
}

// TestSplitDiffFilesRenderedDeltaOutput verifies that splitting a
// delta-rendered diff (which rewrites "diff --git" header lines) returns only
// a single chunk — demonstrating WHY we split on the raw diff instead.
// renderDiffFiles must be used for correct per-file rendering.
func TestSplitDiffFilesRenderedDeltaOutput(t *testing.T) {
	// Simulate what delta does: it replaces the "diff --git" line with styled
	// output that no longer starts with "diff --git ".
	deltaRendered := `━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
foo.go
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
 1  │-old
 1  │+new
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
bar.go
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
 1  │-x
 1  │+y
`
	files := splitDiffFiles(deltaRendered)
	// Delta output has no "diff --git" lines, so everything is one chunk (or zero).
	if len(files) > 1 {
		t.Fatalf("expected 0 or 1 chunks from delta output (no git markers), got %d", len(files))
	}
}

func TestInboxTitleDoesNotChangePaneGeometryWithSelectedContent(t *testing.T) {
	short := model.PullRequest{Number: 1, Repo: "org/repo", Title: "short"}
	long := model.PullRequest{Number: 2, Repo: "org/repo", Title: strings.Repeat("long-title-", 12)}

	base := modelWithPRs([]model.PullRequest{short, long}, 0)
	base.width = 90
	base.height = 24
	base.mode = ModeInbox
	shortView := base.View().Content

	base.selected = 1
	longView := base.View().Content

	if got, want := lipWidthOfFirstLine(shortView), lipWidthOfFirstLine(longView); got != want {
		t.Fatalf("pane width changed with selected PR content: %d vs %d", got, want)
	}
	if got, want := len(strings.Split(shortView, "\n")), len(strings.Split(longView, "\n")); got != want {
		t.Fatalf("pane height changed with selected PR content: %d vs %d", got, want)
	}
}

func TestDiffHorizontalScrollMovesXOffset(t *testing.T) {
	m := minimalModel()
	m.width = 120
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("abcdefghijklmnopqrstuvwxyz", 8)
	m.syncDiffVP()

	initial := m.diffPanel(m.width, m.height)
	if !strings.Contains(initial, "abcd") {
		t.Fatalf("initial diff view missing expected prefix: %q", initial)
	}

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	afterRight := m.diffPanel(m.width, m.height)
	if afterRight == initial {
		t.Fatal("diff view did not change after right key")
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m = next.(Model)
	afterLeft := m.diffPanel(m.width, m.height)
	if afterLeft != initial {
		t.Fatalf("diff view not restored after left key")
	}
}

func TestInboxSelectedPRStaysWithinWidth(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number:   1,
		Repo:     "org/repo",
		Title:    "very long title with wide chars 測試 測試 測試",
		Author:   "author",
		CIStatus: "passing",
		Skipped:  true,
	}}, 0)
	m.width = 28
	m.height = 12
	view := m.inboxPanel(m.width, m.height)
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(stripANSI(line)) > m.width-4 {
			t.Fatalf("line over width: %q", line)
		}
	}
	if strings.Contains(view, ">") {
		t.Fatalf("selected inbox row still has cursor: %q", view)
	}
}

func TestInboxTitleDropsZeroPadding(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 12}, {Number: 11}}, 0)
	if got := m.inboxTitle(); got != "Inbox (1/2)" {
		t.Fatalf("inboxTitle = %q, want %q", got, "Inbox (1/2)")
	}
}

func TestInboxScrollKeepsSelectedPRVisible(t *testing.T) {
	prs := make([]model.PullRequest, 8)
	for i := range prs {
		prs[i] = model.PullRequest{Number: i + 1, Repo: "org/repo", Title: strings.Repeat("item-", i+1), Author: "author", CIStatus: "passing"}
	}
	m := modelWithPRs(prs, len(prs)-1)
	m.width = 48
	m.height = 12
	view := m.inboxPanel(m.width, m.height)
	if !strings.Contains(view, prs[len(prs)-1].Title) {
		t.Fatalf("inbox view missing selected PR title %q: %q", prs[len(prs)-1].Title, view)
	}
	if !strings.Contains(stripANSI(view), "ci") || !strings.Contains(view, "#8 by author") {
		t.Fatalf("inbox view missing full selected PR details: %q", view)
	}
}

func TestLayoutUsesFullHeight(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author", CIStatus: "passing"}}, 0)
	m.width = 120
	m.height = 20
	view := m.View().Content
	got := len(strings.Split(strings.TrimRight(view, "\n"), "\n"))
	if got != m.height {
		t.Fatalf("layout height = %d, want %d", got, m.height)
	}
}

func TestLayoutUsesFullWidth(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author", CIStatus: "passing"}}, 0)
	m.width = 120
	m.height = 20
	view := m.View().Content
	for _, line := range strings.Split(strings.TrimRight(view, "\n"), "\n") {
		if got := lipgloss.Width(stripANSI(line)); got != m.width {
			t.Fatalf("line width = %d, want %d: %q", got, m.width, line)
		}
	}
}

func TestDiffVerticalScrollMovesYOffset(t *testing.T) {
	m := minimalModel()
	m.width = 120
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("line\n", 80)
	m.resizeViewports()

	initial := m.diffVP.YOffset()
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.diffVP.YOffset() <= initial {
		t.Fatalf("diff YOffset did not move down after down key: %d -> %d", initial, m.diffVP.YOffset())
	}

	afterDown := m.diffVP.YOffset()
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	m = next.(Model)
	if m.diffVP.YOffset() <= afterDown {
		t.Fatalf("diff YOffset did not move down after pgdown: %d -> %d", afterDown, m.diffVP.YOffset())
	}
}

func TestSummarySelectedFileFlushLeftAndHighlighted(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number: 1,
		Repo:   "org/repo",
		Title:  "title",
		Author: "author",
		Files:  []model.ChangedFile{{Path: "a/very/long/path/name.go", Status: "M"}, {Path: "other.go", Status: "A"}},
	}}, 0)
	m.width = 40
	m.height = 14
	m.focus = FocusSummary
	m.fileIndex = 0
	view := m.summaryPanel(m.width, m.height)
	if strings.Contains(view, ">") {
		t.Fatalf("selected summary row still has cursor: %q", view)
	}
	if !strings.Contains(view, "name.go") {
		t.Fatalf("selected file path missing: %q", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(stripANSI(line)) > m.width-4 {
			t.Fatalf("summary line over width: %q", line)
		}
	}
}

func TestTruncateANSIWidthUsesRequestedWidth(t *testing.T) {
	got := lipgloss.Width(stripANSI(truncateANSIWidth("abcdef", 6)))
	if got != 6 {
		t.Fatalf("truncate width = %d, want 6", got)
	}
}

func TestLeftTruncatePath(t *testing.T) {
	cases := []struct {
		path string
		maxW int
		want string
	}{
		// Fits: no truncation.
		{"sa.tf", 20, "sa.tf"},
		// Whole trailing directories fit exactly.
		{"terraform/accounts/sa.tf", 16, "…/accounts/sa.tf"},
		{"terraform/accounts/emea/eks/sa.tf", 16, "…/emea/eks/sa.tf"},
		// Include partial directories rather than leaving spare columns.
		{"terraform/accounts/sa.tf", 20, "…form/accounts/sa.tf"},
		{"terraform/accounts/emea/eks/sa.tf", 10, "…eks/sa.tf"},
		// Measure terminal columns, not bytes, and keep Unicode intact.
		{"配置/sa.tf", 10, "配置/sa.tf"},
		{"root/配置/sa.tf", 11, "…配置/sa.tf"},
		{"root/配置/sa.tf", 10, "…置/sa.tf"},
		{"root/配置/sa.tf", 9, "…置/sa.tf"},
		{"root/cafe\u0301.tf", 8, "…cafe\u0301.tf"},
		{"café.tf", 5, "…é.tf"},
		// Filename itself wider than maxW: hard right-truncate with ellipsis.
		{"verylongfilename.tf", 5, "…e.tf"},
		// Zero width.
		{"terraform/sa.tf", 0, ""},
		{"terraform/sa.tf", 1, "…"},
	}
	for _, tc := range cases {
		got := leftTruncatePath(tc.path, tc.maxW)
		if got != tc.want {
			t.Errorf("leftTruncatePath(%q, %d) = %q, want %q", tc.path, tc.maxW, got, tc.want)
		}
		if lipgloss.Width(got) > tc.maxW {
			t.Errorf("leftTruncatePath(%q, %d) exceeds available columns: %q", tc.path, tc.maxW, got)
		}
	}
}

func groupedFileSummaryPR() model.PullRequest {
	return model.PullRequest{Files: []model.ChangedFile{
		{Path: "terraform/accounts/emea-staging/db/_provider.tf", Status: "modified", Deletions: 6},
		{Path: "terraform/accounts/emea-staging/db/main.tf", Status: "modified", Deletions: 13},
		{Path: "terraform/accounts/emea-staging/storage/databases.yaml", Status: "modified", Deletions: 18},
		{Path: "README.md", Status: "added", Additions: 5},
	}}
}

func TestFileSummaryGroupsFilesByDirectoryInAlignedColumns(t *testing.T) {
	pr := groupedFileSummaryPR()
	m := modelWithPRs([]model.PullRequest{pr}, 0)
	m.summaryMode = SummaryModeFiles
	m.fileIndex = -1
	got := strings.Split(strings.TrimRight(stripANSI(m.summaryContent(pr, 60)), "\n"), "\n")
	for i := range got {
		got[i] = strings.TrimRight(got[i], " ")
	}
	want := []string{
		"terraform/accounts/emea-staging/db/",
		"  _provider.tf             -6",
		"  main.tf                 -13",
		"terraform/accounts/emea-staging/storage/",
		"  databases.yaml          -18",
		"./",
		"  README.md      added +5",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("grouped file summary =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFileSummaryTruncatesHeadersAndNamesWithinPane(t *testing.T) {
	pr := model.PullRequest{Files: []model.ChangedFile{{
		Path: "terraform/accounts/emea-staging/db/very_long_filename.tf", Status: "modified", Additions: 5,
	}}}
	m := modelWithPRs([]model.PullRequest{pr}, 0)
	m.summaryMode = SummaryModeFiles
	view := stripANSI(m.summaryPanel(30, 6))
	lines := strings.Split(view, "\n")
	if got, want := strings.TrimRight(lines[0], " "), "…ccounts/emea-staging/db/"; got != want {
		t.Fatalf("directory header = %q, want %q", got, want)
	}
	if got, want := strings.TrimRight(lines[1], " "), "  very_long_filename.… +5"; got != want {
		t.Fatalf("file row = %q, want %q", got, want)
	}
	for _, line := range lines {
		if lipgloss.Width(line) > 26 {
			t.Fatalf("file summary exceeds pane width: %q", line)
		}
	}
	for _, line := range lines[2:] {
		if strings.TrimSpace(line) != "" {
			t.Fatalf("file summary wrapped: %q", view)
		}
	}
}

func TestFileSummaryScrollAccountsForDirectoryHeaders(t *testing.T) {
	pr := groupedFileSummaryPR()
	m := modelWithPRs([]model.PullRequest{pr}, 0)
	m.summaryMode = SummaryModeFiles
	m.width = 120
	m.height = 40
	m.syncSummaryVP()
	m.summaryVP.SetHeight(3)

	// databases.yaml renders on line 4 (headers on lines 0 and 3).
	m.fileIndex = 2
	m.syncSummaryVPScroll()
	if m.summaryVP.YOffset() != 2 {
		t.Fatalf("YOffset scrolling down = %d, want 2", m.summaryVP.YOffset())
	}

	// README.md renders on line 6.
	m.fileIndex = 3
	m.syncSummaryVPScroll()
	if m.summaryVP.YOffset() != 4 {
		t.Fatalf("YOffset scrolling to last file = %d, want 4", m.summaryVP.YOffset())
	}

	// Scrolling up to the first file of a group keeps its header visible.
	m.fileIndex = 2
	m.syncSummaryVPScroll()
	if m.summaryVP.YOffset() != 3 {
		t.Fatalf("YOffset scrolling up = %d, want 3", m.summaryVP.YOffset())
	}
	m.fileIndex = 1
	m.syncSummaryVPScroll()
	// Keep a row of preceding context even in this three-row pane.
	if m.summaryVP.YOffset() != 1 {
		t.Fatalf("YOffset scrolling up within group = %d, want 1", m.summaryVP.YOffset())
	}
}

func TestLeftColumnHeightsShrinkInboxWhenUnfocused(t *testing.T) {
	m := minimalModel()
	inboxH, summaryH := m.leftColumnHeights(40)
	m.focus = FocusSummary
	m.mode = ModeDetail
	gotI, gotS := m.leftColumnHeights(40)
	if gotI >= inboxH || gotS <= summaryH || gotI+gotS != 40 || gotI < inboxMinContentRows+paneFrame {
		t.Fatalf("heights focused %d/%d, unfocused %d/%d", inboxH, summaryH, gotI, gotS)
	}
}

func TestNumberKeysSwitchSummaryModeGlobally(t *testing.T) {
	m := minimalModel()
	m = pressKey(m, "2")
	if m.summaryMode != SummaryModeCommits {
		t.Fatalf("summaryMode after 2 = %v, want %v", m.summaryMode, SummaryModeCommits)
	}
	m = pressKey(m, "3")
	if m.summaryMode != SummaryModeComments {
		t.Fatalf("summaryMode after 3 = %v, want %v", m.summaryMode, SummaryModeComments)
	}
	m = pressKey(m, "1")
	if m.summaryMode != SummaryModeFiles {
		t.Fatalf("summaryMode after 1 = %v, want %v", m.summaryMode, SummaryModeFiles)
	}
}

func TestCommandOverlayPreservesSelectedInboxColors(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number:   1,
		Repo:     "org/repo",
		Title:    "selected title",
		Author:   "author",
		CIStatus: "passing",
	}}, 0)
	m.width = 100
	m.height = 20
	m.theme = theme.Default()
	m.mode = ModeCommand
	m.focus = FocusInbox
	m.resizeViewports()

	view := m.View().Content
	want := m.theme.Styles.TitleStrong.Render("selected title")
	if !strings.Contains(view, want) {
		t.Fatalf("selected title colors not preserved; missing %q in %q", want, view)
	}
}

func TestApprovalViewUsesModalOverlayWhenSized(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number:   1,
		Repo:     "org/repo",
		Title:    "selected title",
		Author:   "author",
		CIStatus: "passing",
	}}, 0)
	m.width = 100
	m.height = 20
	m.theme = theme.Default()
	m = pressKey(m, "a")
	m.focus = FocusInbox
	m.resizeViewports()

	view := stripANSI(m.View().Content)
	if !strings.Contains(view, "selected title") || !strings.Contains(view, "Inbox (1/1)") {
		t.Fatalf("approval view should render over inbox layout: %q", view)
	}
	if strings.Contains(view, "Press y to approve") {
		t.Fatalf("approval view should not use legacy full-screen prompt: %q", view)
	}
	if !strings.Contains(view, m.actionAlias("approve-confirm")+" approve  "+m.actionAlias("approve-cancel")+" cancel") {
		t.Fatalf("approval view missing modal controls: %q", view)
	}
}

func TestCommentPaneStripsEmojiShortcodes(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number: 1,
		Repo:   "org/repo",
		Title:  "title",
		Author: "author",
		Comments: []model.PRComment{{
			Author: "alice",
			Body:   ":rocket: ship it :white_check_mark:",
		}},
	}}, 0)
	m.width = 60
	m.height = 14
	m.summaryMode = SummaryModeComments

	view := stripANSI(m.diffPanel(m.width, m.height))
	if strings.Contains(view, ":rocket:") || strings.Contains(view, ":white_check_mark:") {
		t.Fatalf("emoji shortcodes not stripped: %q", view)
	}
	if !strings.Contains(view, "ship it") {
		t.Fatalf("comment text missing: %q", view)
	}
}

func TestCommentPaneTruncatesLongLines(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number: 1,
		Repo:   "org/repo",
		Title:  "title",
		Author: "author",
		Comments: []model.PRComment{{
			Author: "bot",
			Body:   strings.Repeat("0123456789", 12),
		}},
	}}, 0)
	m.width = 44
	m.height = 14
	m.summaryMode = SummaryModeComments
	view := m.diffPanel(m.width, m.height)
	lines := strings.Split(view, "\n")
	bodyLines := 0
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(stripANSI(line)) > m.paneInnerWidth(m.width, FocusDiff) {
			t.Fatalf("comment pane line over width: %q", line)
		}
		if strings.Contains(line, "0123456789") {
			bodyLines++
		}
	}
	if bodyLines != 1 {
		t.Fatalf("long comment body wrapped into %d lines, want 1: %#v", bodyLines, lines)
	}
}

func TestCommitSummaryUsesAvailableWidth(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{
		Number: 1,
		Repo:   "org/repo",
		Title:  "title",
		Author: "author",
		Commits: []model.PRCommit{{
			OID:      "1234567890abcdef",
			Headline: strings.Repeat("x", 80),
			Author:   "alice",
		}},
	}}, 0)
	m.width = 44
	m.height = 14
	m.summaryMode = SummaryModeCommits
	view := m.summaryPanel(m.width, m.height)
	lines := strings.Split(view, "\n")
	if len(lines) == 0 {
		t.Fatal("empty commit summary view")
	}
	if got := lipgloss.Width(stripANSI(lines[0])); got < m.width-10 {
		t.Fatalf("commit headline used too little width: %d", got)
	}
}

func TestDiffPanelHonorsPassedWidth(t *testing.T) {
	m := minimalModel()
	m.width = 140
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("abcdefghijklmnopqrstuvwxyz", 8)
	m.syncDiffVP()

	paneW := 44
	view := m.diffPanel(paneW, 10)
	maxLineW := m.diffContentWidth(m.paneInnerWidth(paneW, FocusDiff))
	for _, line := range strings.Split(view, "\n") {
		if got := lipgloss.Width(stripANSI(line)); got != maxLineW {
			t.Fatalf("diff line width = %d, want %d: %q", got, maxLineW, line)
		}
	}
}

func TestDiffPanelHorizontalScrollShowsLaterContentWithoutWrapping(t *testing.T) {
	m := minimalModel()
	m.width = 120
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", 4)
	m.resizeViewports()

	initial := m.diffPanel(m.diffPaneOuterWidth(), 10)
	if !strings.Contains(initial, "0123456789") {
		t.Fatalf("initial diff missing prefix: %q", initial)
	}

	m = pressSpecial(m, tea.KeyRight)
	afterRight := m.diffPanel(m.diffPaneOuterWidth(), 10)
	if afterRight == initial {
		t.Fatal("diff did not change after horizontal scroll")
	}
	for _, line := range strings.Split(afterRight, "\n") {
		if got := lipgloss.Width(stripANSI(line)); got != m.diffVP.Width() {
			t.Fatalf("scrolled diff line width = %d, want %d: %q", got, m.diffVP.Width(), line)
		}
	}
}

func TestWideLayoutWithDiffUsesFullWidth(t *testing.T) {
	for _, width := range []int{119, 120, 121} {
		m := modelWithPRs([]model.PullRequest{{
			Number: 1,
			Repo:   "org/repo",
			Title:  "title",
			Author: "author",
		}}, 0)
		m.width = width
		m.height = 20
		m.mode = ModeDiff
		m.focus = FocusDiff
		m.diffEnabled = true
		m.diff = strings.Repeat("line\n", 20)
		m.resizeViewports()

		view := m.View().Content
		lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
		for _, line := range lines {
			if got := lipgloss.Width(stripANSI(line)); got != m.width {
				t.Fatalf("width %d: line width = %d, want %d: %q", width, got, m.width, line)
			}
		}
	}
}

func TestWideDiffHardTruncatesBeforeRightPadding(t *testing.T) {
	for _, width := range []int{119, 120, 121} {
		m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
		m.width = width
		m.height = 18
		m.mode = ModeDiff
		m.focus = FocusDiff
		m.diffEnabled = true
		m.diff = m.theme.Styles.File.Render("terraform/accounts/emea-production/storage/kafka.tf") + "\n" + strings.Repeat("data.terraform_remote_state.vpc_state.outputs.vpc_id", 4)
		m.resizeViewports()

		paneW := m.diffPaneOuterWidth()
		want := m.diffContentWidth(m.paneInnerWidth(paneW, FocusDiff))
		if m.diffVP.Width() != want {
			t.Fatalf("width %d: diff viewport width = %d, want %d", width, m.diffVP.Width(), want)
		}
		for _, line := range strings.Split(m.diffPanel(paneW, 8), "\n") {
			if got := lipgloss.Width(stripANSI(line)); got != want {
				t.Fatalf("width %d: diff line width = %d, want %d: %q", width, got, want, line)
			}
		}
	}
}

func TestWideLayoutLongDiffDoesNotWrapOrChangeHeight(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
	m.width = 120
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("data.terraform_remote_state.vpc_state.outputs.vpc_id", 6)
	m.resizeViewports()

	view := m.View().Content
	lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
	if len(lines) != m.height {
		t.Fatalf("view height = %d, want %d", len(lines), m.height)
	}
	for _, line := range lines {
		if got := lipgloss.Width(stripANSI(line)); got != m.width {
			t.Fatalf("line width = %d, want %d: %q", got, m.width, line)
		}
	}
}

func TestWideLayoutTabbedDiffDoesNotExceedTerminalWidth(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
	m.width = 120
	m.height = 20
	m.mode = ModeDiff
	m.focus = FocusDiff
	m.diffEnabled = true
	m.diff = strings.Repeat("\tdata.terraform_remote_state.vpc_state.outputs.vpc_id", 6)
	m.resizeViewports()

	for _, line := range strings.Split(strings.TrimRight(m.View().Content, "\n"), "\n") {
		if strings.Contains(line, "\t") {
			t.Fatalf("rendered line still contains tab: %q", line)
		}
		if got := lipgloss.Width(stripANSI(line)); got > m.width {
			t.Fatalf("line width = %d, want <= %d: %q", got, m.width, line)
		}
	}
}

func TestSummaryHeaderShowsActiveModeAndFooterDropsShortcut(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
	m.width = 100
	m.height = 18
	m.mode = ModeDetail
	m.focus = FocusSummary
	m.summaryMode = SummaryModeCommits
	view := m.View().Content
	if strings.Contains(view, "1/2/3 summary") {
		t.Fatalf("footer still shows summary shortcut: %q", view)
	}
	if !strings.Contains(stripANSI(view), "Summary [1] [2 commits] [3]") {
		t.Fatalf("summary header missing mode numbers: %q", view)
	}
}

func TestRKeyRefreshesSelectedPR(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
	m.mode = ModeDetail

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = next.(Model)

	if cmd == nil {
		t.Fatal("r should return selected refresh command")
	}
	pr, _ := m.current()
	if pills := m.prActionPills(pr); m.statusActive || pills[0].label != "refreshing" {
		t.Fatalf("header = %q, pills = %+v, want refreshing on the row", m.statusText, pills)
	}
}

func TestRefreshAllCommandRefreshesInbox(t *testing.T) {
	cfg := config.Default()
	action := cfg.Actions["refresh-inbox"]
	action.Commands = []string{"refresh-all"}
	cfg.Actions["refresh-inbox"] = action
	m, _ := configuredModel(t, cfg, true)
	m.mode = ModeCommand
	m.prevMode = ModeDetail
	m.commandInput = "refresh-all"

	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	if cmd == nil {
		t.Fatal(":refresh-all should return refresh command")
	}
	if !m.inboxRefreshing || m.inboxRefreshLabel(timeNow()) != "refreshing…" || m.statusActive {
		t.Fatalf("expected manual Inbox refresh feedback, header=%q", m.statusText)
	}
}

// TestStripNonSGRRemovesEraseLineKeepsColor verifies that non-SGR CSI escape
// sequences emitted by delta (e.g. ESC[0K) are stripped while SGR color codes
// are preserved. Leaked ESC[0K caused diff lines to wrap/misalign in the
// terminal because it measures as zero width but erases columns when rendered.
func TestStripNonSGRRemovesEraseLineKeepsColor(t *testing.T) {
	in := "\x1b[31mred\x1b[0m text\x1b[0K end\x1b[2J\x1b[?25h done"
	got := stripNonSGR(in)
	if !strings.Contains(got, "\x1b[31m") || !strings.Contains(got, "\x1b[0m") {
		t.Fatalf("stripNonSGR dropped SGR color codes: %q", got)
	}
	for _, seq := range []string{"\x1b[0K", "\x1b[2J", "\x1b[?25h"} {
		if strings.Contains(got, seq) {
			t.Fatalf("stripNonSGR kept non-SGR CSI %q: %q", seq, got)
		}
	}
	if stripANSI(got) != "red text end done" {
		t.Fatalf("unexpected visible text: %q", stripANSI(got))
	}
}

// TestPaneRendersExactAllocatedWidth guards against subtracting the border or
// padding twice when sizing a pane, leaving dead space at the right edge.
func TestPaneRendersExactAllocatedWidth(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo", Title: "x"}}, 0)
	m.theme = theme.Default()
	m.width = 120
	m.height = 24
	for _, focus := range []Focus{FocusInbox, FocusDiff} {
		for _, w := range []int{10, 30, 69, 100} {
			box := m.pane("Title", "content line", w, 6, focus)
			top := strings.SplitN(box, "\n", 2)[0]
			if got := lipgloss.Width(stripANSI(top)); got != w {
				t.Fatalf("focus=%v alloc=%d: pane outer width = %d, want %d", focus, w, got, w)
			}
		}
	}
}

// TestWideLayoutBodyFillsTerminalWidth guards Bug 2 end-to-end with the real
// bordered theme: every rendered line (incl. the diff pane right border) must
// span exactly the terminal width, leaving no dead space on the right.
func TestWideLayoutBodyFillsTerminalWidth(t *testing.T) {
	for _, width := range []int{110, 113, 120, 160, 200} {
		m := modelWithPRs([]model.PullRequest{{Number: 7933, Repo: "org/repo", Title: "title", Author: "author"}}, 0)
		m.theme = theme.Default()
		m.width = width
		m.height = 24
		m.mode = ModeDetail
		m.focus = FocusDiff
		m.diffEnabled = true
		m.diff = strings.Repeat("| EBS latency, IOPS saturation, full disk | ebs.md | EC2 |\n", 20)
		m.resizeViewports()
		for i, line := range strings.Split(m.View().Content, "\n") {
			if got := lipgloss.Width(stripANSI(line)); got != width {
				t.Fatalf("width=%d line %d width = %d, want %d: %q", width, i, got, width, stripANSI(line))
			}
		}
	}
}

// TestDiffContentNoLeakedNonSGREscapes ensures non-SGR CSI escapes are removed
// from delta output at ingest (guards Bug 1).
func TestDiffContentNoLeakedNonSGREscapes(t *testing.T) {
	in := "162\x1b[0K| line one |\n163| line two |\x1b[0K\n"
	if csiNonSGRPattern.MatchString(stripNonSGR(in)) {
		t.Fatalf("non-SGR CSI escape survived stripNonSGR: %q", stripNonSGR(in))
	}
}

func TestColorschemePicker(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Number: 1, Repo: "org/repo"}}, 0)

	// Open via the colorscheme action.
	action, _ := m.actions.actionByID("colorscheme")
	next, _ := m.executeAction(action)
	m = next.(Model)
	if m.mode != ModeColorscheme {
		t.Fatalf("mode = %v, want ModeColorscheme", m.mode)
	}

	// j moves cursor down
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	if m.colorschemeIndex != 1 {
		t.Fatalf("colorschemeIndex = %d, want 1 after j", m.colorschemeIndex)
	}

	// esc reverts and closes
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.mode == ModeColorscheme {
		t.Fatal("mode should not be ModeColorscheme after esc")
	}
}

func lipWidthOfFirstLine(s string) int {
	line := strings.SplitN(s, "\n", 2)[0]
	return lipgloss.Width(stripANSI(line))
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		}())
}

func TestAutoDetailsCmdFetchesMissingDetailsOnce(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{
		{Number: 1, Repo: "org/repo", DetailsLoaded: true, ReviewCommentsLoaded: true, ReviewersLoaded: true, ConversationCommentsLoaded: true, ReviewActivityLoaded: true},
		{Number: 2, Repo: "org/repo"},
	}, 0)

	if cmd := m.autoDetailsCmd(); cmd != nil {
		t.Fatal("loaded PR should not refetch details")
	}
	m.selected = 1
	if cmd := m.autoDetailsCmd(); cmd == nil {
		t.Fatal("PR without details should fetch them")
	}
	if cmd := m.autoDetailsCmd(); cmd != nil {
		t.Fatal("details fetch should not repeat for the same PR version")
	}
	m.prs[1].UpdatedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if cmd := m.autoDetailsCmd(); cmd == nil {
		t.Fatal("updated PR should fetch details again")
	}
}

// atlantisGuardModel builds a model with a cache store (RefreshPR writes to it),
// one selected PR, and the provided actions registered.
func atlantisGuardModel(t *testing.T, cfg config.Config, pr model.PullRequest) (Model, *commentRecordingGitHub) {
	t.Helper()
	provider := &commentRecordingGitHub{}
	m, err := New(app.New(provider, cache.NewMemoryStore()), "org/repo", 0, "", cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.mode = ModeInbox
	m.focus = FocusInbox
	m.width = 120
	m.height = 40
	m.prs = []model.PullRequest{pr}
	m.allPRs = m.prs
	m.selected = 0
	m.diffEnabled = false
	return m, provider
}

func runAtlantis(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	m, post := keyUpdateResult(m, commandResult[prActionResult](t, cmd))
	if post != nil {
		m = deliver(m, commandResult[prActionResult](t, post))
	}
	return m
}

// typeComment types text into the comment editor using real key events.
func typeComment(m Model, text string) Model {
	for _, r := range text {
		next, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(Model)
	}
	return m
}

func atlantisDialogText(m Model) string {
	return stripANSI(m.atlantisGuardPanel())
}

func atlantisConfig() config.Config {
	cfg := config.Default()
	enabled := true
	cfg.Atlantis.Enabled = &enabled
	return cfg
}

func TestAtlantisPlanBlockedWhileRunningFreeText(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{{Context: "atlantis/plan", State: "PENDING"}}}

	m = updateKey(m, "c")
	assertMode(t, m, ModeComment)
	m = typeComment(m, "atlantis plan")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if len(provider.comments) != 0 {
		t.Fatalf("comment posted before check: %#v", provider.comments)
	}
	m = runAtlantis(t, m, cmd)
	assertMode(t, m, ModeDetail)
	assertAtlantisPrompt(t, m)
	if !strings.Contains(atlantisDialogText(m), "running") {
		t.Fatalf("dialog = %q, want 'running'", atlantisDialogText(m))
	}
	m = updateKey(m, "esc")
	assertMode(t, m, ModeDetail)
	if len(provider.comments) != 0 {
		t.Fatalf("comments = %#v, want none after cancel", provider.comments)
	}
}

func TestAtlantisSendAnywayPosts(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{{Context: "atlantis/plan", State: "PENDING"}}}

	m = updateKey(m, "c")
	m = typeComment(m, "atlantis plan")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	m, recheck := keyUpdate(m, "y")
	runAtlantis(t, m, recheck)
	assertCommentBody(t, provider, "atlantis plan")
}

func TestAtlantisApplyBlockedPresetConfirm(t *testing.T) {
	cfg := atlantisConfig()
	confirm := true
	cfg.Actions["atlantis-apply"] = config.ActionConfig{Operation: "comment", Comment: "atlantis apply", Commands: []string{"aa"}, Confirm: &confirm}
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc"}

	m = openCommandAndType(m, "aa")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	if !strings.Contains(atlantisDialogText(m), "no Atlantis plan") {
		t.Fatalf("dialog = %q, want 'no plan'", atlantisDialogText(m))
	}
	m, recheck := keyUpdate(m, "y")
	m = runAtlantis(t, m, recheck)
	if len(provider.comments) != 1 || provider.comments[0] != "atlantis apply" {
		t.Fatalf("comments = %#v, want one atlantis apply", provider.comments)
	}
	assertMode(t, m, ModeInbox)
}

func TestAtlantisApplyAllowedFallsThroughToConfirmation(t *testing.T) {
	cfg := atlantisConfig()
	confirm := true
	cfg.Actions["atlantis-apply"] = config.ActionConfig{Operation: "comment", Comment: "atlantis apply", Commands: []string{"aa"}, Confirm: &confirm}
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{
			{Context: "atlantis/plan", State: "SUCCESS"},
			{Context: "atlantis/policy_check", State: "SUCCESS"},
		}}

	m = openCommandAndType(m, "aa")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	if dialog := atlantisDialogText(m); !strings.Contains(dialog, " confirm ") || strings.Contains(dialog, "send anyway") {
		t.Fatalf("ordinary confirmation choices: %q", dialog)
	}
	m, recheck := keyUpdate(m, "y")
	runAtlantis(t, m, recheck)
	assertCommentBody(t, provider, "atlantis apply")
}

func TestAtlantisPlanImmediatePresetGuarded(t *testing.T) {
	cfg := atlantisConfig()
	confirm := false
	cfg.Actions["atlantis-plan"] = config.ActionConfig{Operation: "comment", Comment: "atlantis plan", Keys: []string{"P"}, Confirm: &confirm}

	// Blocked PR -> dialog.
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{{Context: "atlantis/plan", State: "PENDING"}}}
	next, cmd := m.Update(tea.KeyPressMsg{Text: "P"})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	if len(provider.comments) != 0 {
		t.Fatalf("comments = %#v, want none while blocked", provider.comments)
	}

	// Clean PR -> posts directly.
	m, provider = atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc"}
	next, cmd = m.Update(tea.KeyPressMsg{Text: "P"})
	runAtlantis(t, next.(Model), cmd)
	assertCommentBody(t, provider, "atlantis plan")
}

func TestAtlantisTargetErrorCannotBeOverridden(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.actionCheckErr = errors.New("network unavailable")

	m = updateKey(m, "c")
	m = typeComment(m, "atlantis plan")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	pr, _ := m.current()
	if !strings.Contains(m.prActionPills(pr)[0].label, "network unavailable") {
		t.Fatalf("missing check failure: %v", m.prActionPills(pr))
	}
	if m.pendingPRAction() != nil || len(provider.comments) != 0 {
		t.Fatal("unverified target allowed a send-anyway prompt")
	}
}

func TestAtlantisRecentPlanBlocksApply(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo", HeadRefOID: "abc"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc"}

	// Post atlantis plan (allowed on clean PR).
	m = updateKey(m, "c")
	m = typeComment(m, "atlantis plan")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertCommentBody(t, provider, "atlantis plan")

	// Now apply: a passed plan whose StartedAt predates the post -> blocked.
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{
			{Context: "atlantis/plan", State: "SUCCESS", StartedAt: timeNow().Add(-time.Hour)},
			{Context: "atlantis/policy_check", State: "SUCCESS"},
		}}
	m = updateKey(m, "c")
	m = typeComment(m, "atlantis apply")
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	if !strings.Contains(atlantisDialogText(m), "just requested") {
		t.Fatalf("dialog = %q, want 'just requested'", atlantisDialogText(m))
	}
}

func TestNonAtlantisCommentBypassesGuard(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})

	m = updateKey(m, "c")
	m = typeComment(m, "hello")
	m = updateKey(m, "enter")
	assertCommentBody(t, provider, "hello")
	if len(provider.prCalls) != 1 || len(m.prActions) != 0 {
		t.Fatal("ordinary comment used the queue or verified Atlantis")
	}
}

func TestAtlantisGuardDisabled(t *testing.T) {
	cfg := config.Default()
	disabled := false
	cfg.Atlantis.Enabled = &disabled
	pr := model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc"}
	m, provider := atlantisGuardModel(t, cfg, pr)
	provider.getPR = pr

	m = updateKey(m, "c")
	m = typeComment(m, "atlantis apply")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAtlantis(t, next.(Model), cmd)
	if want := []string{"verify:1:false", "comment:1:atlantis apply"}; !reflect.DeepEqual(provider.prCalls, want) {
		t.Fatalf("calls = %v, want %v", provider.prCalls, want)
	}
	assertCommentBody(t, provider, "atlantis apply")
}

func TestAtlantisPresetConfirmRecordsRecentPlan(t *testing.T) {
	cfg := atlantisConfig()
	confirm := true
	cfg.Actions["atlantis-plan"] = config.ActionConfig{Operation: "comment", Comment: "atlantis plan", Commands: []string{"ap"}, Confirm: &confirm}
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo", HeadRefOID: "old"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "new"}

	m = openCommandAndType(m, "ap")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	m, recheck := keyUpdate(m, "y")
	m = runAtlantis(t, m, recheck)
	assertCommentBody(t, provider, "atlantis plan")
	assertMode(t, m, ModeInbox)
	if _, ok := m.recentPlans[recentPlanKey{repo: "org/repo", number: 1, head: "new"}]; !ok {
		t.Fatalf("recentPlans = %#v, want entry for refreshed head", m.recentPlans)
	}
}

func TestAtlantisPRClosedDuringCheck(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "MERGED"}

	m = updateKey(m, "c")
	m = typeComment(m, "atlantis apply")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	if len(provider.comments) != 0 || len(m.prActions) != 0 || len(m.prs) != 0 || m.mode != ModeInbox {
		t.Fatalf("closed PR: comments=%#v queues=%d prs=%d mode=%v", provider.comments, len(m.prActions), len(m.prs), m.mode)
	}
}

func TestAtlantisConfirmationPreservesAnOpenApproval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		checks []model.Check
	}{
		{"blocked", []model.Check{{Context: "atlantis/plan", State: "PENDING"}}},
		{"allowed", []model.Check{{Context: "atlantis/plan", State: "SUCCESS"}, {Context: "atlantis/policy_check", State: "SUCCESS"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := atlantisConfig()
			confirm := true
			cfg.Actions["atlantis-apply"] = config.ActionConfig{Operation: "comment", Comment: "atlantis apply", Commands: []string{"aa"}, Confirm: &confirm}
			m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
			provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc", Checks: tc.checks}

			m = openCommandAndType(m, "aa")
			next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			m = next.(Model)
			// Open another confirmation before the check result arrives.
			m = pressKey(m, "a")
			assertMode(t, m, ModeConfirmApprove)
			pending := m.pendingAction

			m = runAtlantis(t, m, cmd)
			assertAtlantisPrompt(t, m)
			m, ignored := keyUpdate(m, "y")
			if ignored != nil || m.pendingPRAction() == nil {
				t.Fatal("a response to the original approval was accepted for Atlantis")
			}
			m, recheck := keyUpdateResult(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
			if recheck == nil {
				t.Fatal("ctrl+y did not start a recheck")
			}
			assertMode(t, m, ModeConfirmApprove)
			if !reflect.DeepEqual(m.pendingAction, pending) {
				t.Fatalf("pendingAction = %#v, want %#v", m.pendingAction, pending)
			}
			pr, _ := m.current()
			if len(provider.comments) != 0 || m.prActionPills(pr)[0].label == "confirm apply" {
				t.Fatalf("comments=%#v pills=%#v", provider.comments, m.prActionPills(pr))
			}
		})
	}
}

func TestAtlantisConfirmationWaitsForCopyURLChooser(t *testing.T) {
	for _, decision := range []struct {
		name string
		key  rune
		copy bool
	}{
		{"Enter", tea.KeyEnter, true},
		{"Esc", tea.KeyEsc, false},
	} {
		t.Run(decision.name, func(t *testing.T) {
			cfg := atlantisConfig()
			cfg.CopyURL.Files = config.CopyURLAsk
			confirm := true
			cfg.Actions["atlantis-plan"] = config.ActionConfig{Operation: "comment", Comment: "atlantis plan", Commands: []string{"ap"}, Confirm: &confirm}
			pr := model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc", Files: []model.ChangedFile{{Path: "file.go"}}}
			m, provider := atlantisGuardModel(t, cfg, pr)
			provider.getPR = pr

			m = openCommandAndType(m, "ap")
			m, check := keyUpdateResult(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			m.mode, m.focus, m.summaryMode = ModeDetail, FocusSummary, SummaryModeFiles
			m = pressKey(m, "C")
			m = runAtlantis(t, m, check)
			if view := stripANSI(m.View().Content); !strings.Contains(view, "Copy URL") || m.prConfirmation.token != 0 {
				t.Fatal("Atlantis confirmation interrupted the Copy URL chooser")
			}

			m, cmd := keyUpdateResult(m, tea.KeyPressMsg{Code: decision.key})
			if m.copyPrompt.itemURL != "" || (cmd != nil) != decision.copy {
				t.Fatalf("%s did not close the chooser with the expected clipboard action", decision.name)
			}
			if decision.copy {
				fakeClipboard(t)
				if result := commandResult[clipboardMsg](t, cmd); result.err != nil {
					t.Fatal(result.err)
				}
			}
			assertAtlantisPrompt(t, m)
			m, cmd = keyUpdateResult(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if cmd != nil || m.pendingPRAction() == nil || len(provider.comments) != 0 {
				t.Fatal("Enter from the chooser authorized Atlantis")
			}
			_, cmd = keyUpdateResult(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
			if cmd == nil {
				t.Fatal("Ctrl+Y did not start an Atlantis recheck")
			}
		})
	}
}

func TestAtlantisGuardDialogShowsChoices(t *testing.T) {
	cfg := atlantisConfig()
	m, provider := atlantisGuardModel(t, cfg, model.PullRequest{Number: 1, Repo: "org/repo"})
	provider.getPR = model.PullRequest{Number: 1, Repo: "org/repo", State: "OPEN", HeadRefOID: "abc",
		Checks: []model.Check{{Context: "atlantis/plan", State: "PENDING"}}}

	m = updateKey(m, "c")
	m = typeComment(m, "atlantis plan")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runAtlantis(t, next.(Model), cmd)
	assertAtlantisPrompt(t, m)
	view := stripANSI(m.View().Content)
	for _, want := range []string{"atlantis plan on #1?", "send anyway", "cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
}

func TestSelectedPRLoadsMissingReviewActivity(t *testing.T) {
	pr := model.PullRequest{Repo: "org/repo", Number: 1, DetailsLoaded: true, ReviewCommentsLoaded: true, ReviewersLoaded: true, ConversationCommentsLoaded: true}
	m := modelWithPRs([]model.PullRequest{pr}, 0)
	m.app = app.New(&commentRecordingGitHub{}, cache.NewMemoryStore())
	if m.autoDetailsCmd() == nil {
		t.Fatal("legacy cached details should fetch review activity")
	}
	m.prs[0].ReviewActivityLoaded = true
	if m.autoDetailsCmd() != nil {
		t.Fatal("complete details should not be refetched")
	}
}

func TestSelectionFetchesWhenReviewersNotLoaded(t *testing.T) {
	m := modelWithPRs([]model.PullRequest{{Repo: "org/repo", Number: 1, DetailsLoaded: true, ReviewCommentsLoaded: true, ConversationCommentsLoaded: true, ReviewActivityLoaded: true}}, 0)
	m.app = app.New(&commentRecordingGitHub{}, cache.NewMemoryStore())
	if cmd := m.autoDetailsCmd(); cmd == nil {
		t.Fatal("autoDetailsCmd = nil for PR without loaded reviewers")
	}
	m.prs[0].ReviewersLoaded = true
	if cmd := m.autoDetailsCmd(); cmd != nil {
		t.Fatal("autoDetailsCmd fetched a fully loaded PR")
	}
}

// batchMsgs expands a command into its messages, skipping commands that do
// not return promptly (status dismiss ticks).
func batchMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(200 * time.Millisecond):
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, batchMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func assertReviewActionRefreshesPR(t *testing.T, cmd func(*app.App, model.PullRequest, int) tea.Cmd, state string) {
	t.Helper()
	pr := model.PullRequest{Repo: "org/repo", Number: 7, State: "OPEN",
		DetailsLoaded: true, ReviewCommentsLoaded: true, ReviewersLoaded: true,
		Reviewers: []model.Reviewer{{Login: "alice", State: "REQUESTED"}}}
	fresh := pr
	fresh.Reviewers = []model.Reviewer{{Login: "alice", State: state}}
	provider := &commentRecordingGitHub{listedPRs: []model.PullRequest{pr}, getPR: fresh}
	m := modelWithPRs([]model.PullRequest{pr}, 0)
	m.repo = pr.Repo
	m.app = app.New(provider, cache.NewMemoryStore())
	if err := m.app.Cache.Put(pr); err != nil {
		t.Fatal(err)
	}
	msg, ok := cmd(m.app, pr, m.startStatus("reviewing…"))().(actionMsg)
	if !ok || msg.refreshPR == nil || msg.refreshPR.Number != pr.Number {
		t.Fatalf("actionMsg = %#v, want refreshPR for #7", msg)
	}
	next, refresh := m.Update(msg)
	m = next.(Model)
	messages := batchMsgs(refresh)
	if len(messages) != 1 || fmt.Sprintf("%T", messages[0]) != "tea.sequenceMsg" {
		t.Fatalf("review refresh = %#v, want sequential list then PR refresh so the list cannot restore stale reviewers", messages)
	}
	commands := reflect.ValueOf(messages[0])
	if commands.Len() != 2 {
		t.Fatalf("review refresh has %d commands, want list then PR", commands.Len())
	}
	for i := 0; i < commands.Len(); i++ {
		got := commands.Index(i).Interface().(tea.Cmd)()
		if i == 0 {
			if _, ok := got.(refreshMsg); !ok {
				t.Fatalf("first refresh = %T, want refreshMsg", got)
			}
		} else if refreshed, ok := got.(refreshPRMsg); !ok || refreshed.update.Key != keyForPR(pr) {
			t.Fatalf("second refresh = %#v, want refreshPRMsg for #7", got)
		}
		next, _ = m.Update(got)
		m = next.(Model)
	}
	if got, ok := m.current(); !ok || !reflect.DeepEqual(got.Reviewers, fresh.Reviewers) {
		t.Fatalf("reviewers after refresh = %#v, want %#v", got.Reviewers, fresh.Reviewers)
	}
}

func TestApproveRefreshesSelectedPR(t *testing.T) {
	assertReviewActionRefreshesPR(t, func(a *app.App, pr model.PullRequest, owner int) tea.Cmd { return approveCmd(a, pr, owner, 0) }, "APPROVED")
}

func TestRequestChangesRefreshesSelectedPR(t *testing.T) {
	assertReviewActionRefreshesPR(t, func(a *app.App, pr model.PullRequest, owner int) tea.Cmd {
		return requestChangesCmd(a, pr, "", owner, 0)
	}, "CHANGES_REQUESTED")
}

func TestCommentActionDoesNotRefreshPR(t *testing.T) {
	pr := model.PullRequest{Repo: "org/repo", Number: 7}
	msg, ok := commentCmd(app.New(&commentRecordingGitHub{}, cache.NewMemoryStore()), pr, "hi", 0, 0)().(actionMsg)
	if !ok || msg.refreshPR != nil {
		t.Fatalf("comment actionMsg = %#v, want no refreshPR", msg)
	}
}
