package github

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/senilio/zappr/internal/model"
)

func TestParseTime(t *testing.T) {
	got := parseTime("2024-01-02T03:04:05Z")
	want := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("parseTime = %s, want %s", got, want)
	}
}

func TestParseTimeInvalid(t *testing.T) {
	if !parseTime("nope").IsZero() {
		t.Fatal("invalid timestamp should return zero time")
	}
}

func TestListPRsUsesSingleListCallWithoutCommitsOrComments(t *testing.T) {
	dir := t.TempDir()
	callsPath := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "gh")
	response := `[{"number":7,"title":"Draft","isDraft":true,"autoMergeRequest":{"enabledAt":"2026-10-07T10:00:00Z"},"mergeStateStatus":"BEHIND","files":[{"path":"old.go","additions":0,"deletions":4,"changeType":"DELETED"}]}]`
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + testShellQuote(callsPath) + "\nprintf '%s' " + testShellQuote(response) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}

	prs, complete, err := (&GHProvider{Bin: bin}).ListPRs(context.Background(), "owner/repo")
	if err != nil {
		t.Fatalf("ListPRs: %v", err)
	}
	if !complete {
		t.Fatal("complete = false, want true")
	}
	if len(prs) != 1 || !prs[0].Draft || !prs[0].AutoMerge || len(prs[0].Files) != 1 {
		t.Fatalf("PRs not fully decoded: %#v", prs)
	}
	if prs[0].Files[0].Status != "removed" {
		t.Fatalf("file status = %q, want removed", prs[0].Files[0].Status)
	}
	if prs[0].MergeState != "BEHIND" || prs[0].ReviewersLoaded {
		t.Fatalf("MergeState = %q, ReviewersLoaded = %v; want BEHIND, false", prs[0].MergeState, prs[0].ReviewersLoaded)
	}

	data, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatalf("read calls: %v", err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	fields := "number,title,author,url,body,labels,additions,deletions,changedFiles,isDraft,autoMergeRequest,state,headRefOid,statusCheckRollup,reviewDecision,mergeStateStatus,files,updatedAt"
	want := []string{
		"pr list --repo owner/repo --state open --search sort:updated-desc --limit 60 --json " + fields,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestApproveOmitsBodyWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nprintf '%s\n' \"$@\" > " + testShellQuote(argsPath) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}

	provider := &GHProvider{Bin: bin}
	if err := provider.Approve(context.Background(), "owner/repo", 123, ""); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	data, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	got := strings.Fields(string(data))
	want := []string{"pr", "review", "123", "--repo", "owner/repo", "--approve"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestMergePREnablesAutoMerge(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + testShellQuote(argsPath) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}

	provider := &GHProvider{Bin: bin}
	if err := provider.MergePR(context.Background(), "owner/repo", 123); err != nil {
		t.Fatalf("MergePR: %v", err)
	}

	data, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	got := strings.Fields(string(data))
	want := []string{"pr", "merge", "123", "--repo", "owner/repo", "--auto", "--squash", "--delete-branch"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func testShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func TestToggleDraft(t *testing.T) {
	for _, draft := range []bool{true, false} {
		t.Run(fmt.Sprint(draft), func(t *testing.T) {
			dir := t.TempDir()
			argsPath := filepath.Join(dir, "args")
			bin := filepath.Join(dir, "gh")
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + testShellQuote(argsPath) + "\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := (&GHProvider{Bin: bin}).ToggleDraft(context.Background(), "owner/repo", 123, draft); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(argsPath)
			if err != nil {
				t.Fatal(err)
			}
			want := "pr ready 123 --repo owner/repo"
			if draft {
				want = "pr ready 123 --repo owner/repo --undo"
			}
			if got := strings.Join(strings.Fields(string(data)), " "); got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestToggleAutoMerge(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			dir := t.TempDir()
			argsPath := filepath.Join(dir, "args")
			bin := filepath.Join(dir, "gh")
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + testShellQuote(argsPath) + "\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := (&GHProvider{Bin: bin}).ToggleAutoMerge(context.Background(), "owner/repo", 123, enabled); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(argsPath)
			if err != nil {
				t.Fatal(err)
			}
			want := "pr merge 123 --repo owner/repo --disable-auto"
			if enabled {
				want = "pr merge 123 --repo owner/repo --auto --squash --delete-branch"
			}
			if got := strings.Join(strings.Fields(string(data)), " "); got != want {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestGetPRAutoMergeState(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "gh")
			request := "null"
			if enabled {
				request = `{"enabledAt":"2026-10-07T10:00:00Z"}`
			}
			script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "if [ \"$1\" = api ]; then printf '[[]]'; exit; fi\ncase \"$*\" in *autoMergeRequest*) ;; *) exit 1 ;; esac\nprintf '%s' " + testShellQuote(`{"number":123,"autoMergeRequest":`+request+`}`) + "\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 123)
			if err != nil {
				t.Fatal(err)
			}
			if pr.AutoMerge != enabled {
				t.Fatalf("AutoMerge = %v, want %v", pr.AutoMerge, enabled)
			}
		})
	}
}

func TestListPRsAndGetPRDecodeBody(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gh")
	response := `{"number":7,"body":"## Why\nBecause"}`
	script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "if [ \"$1\" = api ]; then printf '[[]]'; exit; fi\ncase \"$*\" in *,body,*) ;; *) exit 1 ;; esac\n" +
		"if [ \"$2\" = list ]; then printf '[%s]' " + testShellQuote(response) + "; else printf '%s' " + testShellQuote(response) + "; fi\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &GHProvider{Bin: bin}
	prs, _, err := provider.ListPRs(context.Background(), "owner/repo")
	if err != nil {
		t.Fatalf("ListPRs: %v", err)
	}
	if len(prs) != 1 || prs[0].Body != "## Why\nBecause" {
		t.Fatalf("list body = %#v", prs)
	}
	pr, err := provider.GetPR(context.Background(), "owner/repo", 7)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	if pr.Body != "## Why\nBecause" {
		t.Fatalf("view body = %q", pr.Body)
	}
}

func TestGetPRParsesReviewers(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gh")
	response := `{"number":1,"mergeStateStatus":"dirty",
	 "latestReviews":[
	   {"author":{"login":"alice"},"state":"APPROVED","submittedAt":"2026-10-30T10:00:00Z"},
	   {"author":{"login":"copilot-pull-request-reviewer"},"state":"COMMENTED","submittedAt":"2026-10-30T10:01:00Z"},
	   {"author":{"login":"bob"},"state":"CHANGES_REQUESTED","submittedAt":"2026-10-30T10:02:00Z"},
	   {"author":{"login":"carol"},"state":"APPROVED","submittedAt":"2026-10-30T10:03:00Z"}],
	 "reviewRequests":[
	   {"__typename":"User","login":"carol"},
	   {"__typename":"User","login":"dan"},
	   {"__typename":"Team","name":"Platform","slug":"platform"}]}`
	script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "if [ \"$1\" = api ]; then printf '[[]]'; exit; fi\ncase \"$*\" in *latestReviews*reviewRequests*mergeStateStatus*) ;; *) exit 1 ;; esac\nprintf '%s' " + testShellQuote(response) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 1)
	if err != nil {
		t.Fatal(err)
	}
	if pr.MergeState != "DIRTY" || !pr.ReviewersLoaded {
		t.Fatalf("MergeState = %q, ReviewersLoaded = %v", pr.MergeState, pr.ReviewersLoaded)
	}
	want := []model.Reviewer{
		{Login: "alice", State: "APPROVED"},
		{Login: "bob", State: "CHANGES_REQUESTED"},
		{Login: "carol", State: "APPROVED"},
		{Login: "dan", State: "REQUESTED"},
		{Login: "platform", State: "REQUESTED"},
		{Login: "copilot-pull-request-reviewer", State: "COMMENTED", Bot: true},
	}
	if !reflect.DeepEqual(pr.Reviewers, want) {
		t.Fatalf("Reviewers = %#v, want %#v", pr.Reviewers, want)
	}
}

func TestGetPRNoReviewersIsLoadedEmpty(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "if [ \"$1\" = api ]; then printf '[[]]'; exit; fi\nprintf '%s' " + testShellQuote(`{"number":2}`) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !pr.ReviewersLoaded || len(pr.Reviewers) != 0 || !pr.ReviewActivityLoaded {
		t.Fatalf("ReviewersLoaded = %v, Reviewers = %#v", pr.ReviewersLoaded, pr.Reviewers)
	}
}

func TestGetPRPreservesBotConversationComments(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gh")
	item := strings.Replace(conversationItem, `"body":"plan"`, `"body":"Plan: 1 to add, 2 to change, 0 to destroy."`, 1)
	script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "case \"$*\" in\n*issues/7/comments*) printf '%s' " + testShellQuote("[["+item+"]]") + ";;\n*pulls/7/comments*) printf '[[]]';;\n*) printf '{\"number\":7}';;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}
	pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 7)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	want := []model.PRComment{{ID: "101", URL: "https://github.com/example/infra/issues/7#issuecomment-101", Author: "deploy-bot[bot]", Body: "Plan: 1 to add, 2 to change, 0 to destroy.", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)}}
	if !pr.DetailsLoaded || !reflect.DeepEqual(pr.Comments, want) {
		t.Fatalf("conversation comments not preserved: %#v", pr)
	}
}

func TestGetPRIncludesReviewBodiesAndPaginatedInlineComments(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gh")
	callsPath := filepath.Join(dir, "calls")
	response := `{"number":7,"comments":[{"author":{"login":"bot"},"body":"Review started","createdAt":"2026-10-14T12:40:07Z"}],"reviews":[{"author":{"login":"bot"},"body":"Code Review summary","submittedAt":"2026-10-14T12:40:53Z","state":"COMMENTED"},{"body":"  ","state":"APPROVED"},{"body":"Draft review","state":"PENDING"}]}`
	pages := `[[{"user":{"login":"bot[bot]"},"body":"Inline finding","path":"roles.tf","line":291,"original_line":290,"side":"RIGHT","created_at":"2026-10-14T12:40:53Z"}],[{"user":{"login":"alice"},"body":"Outdated reply","path":"old.tf","line":null,"original_line":10,"side":"LEFT","in_reply_to_id":123,"created_at":"2026-10-14T12:41:00Z"},{"user":{"login":"bob"},"body":"File comment","path":"file.tf","line":null,"original_line":null,"subject_type":"file","created_at":"2026-10-14T12:42:00Z"}]]`
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + testShellQuote(callsPath) + "\n" + emptyReviewTimelineScript() + "case \"$*\" in\n*issues/7/comments*) printf '%s' " + testShellQuote("[["+conversationItem+"]]") + ";;\n*pulls/7/comments*) printf '%s' " + testShellQuote(pages) + ";;\npr*) printf '%s' " + testShellQuote(response) + ";;\n*) exit 1;;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 7)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	if len(pr.Comments) != 5 {
		t.Fatalf("comments = %#v, want conversation, review body, and all three inline comments", pr.Comments)
	}
	if !pr.DetailsLoaded || !pr.ReviewCommentsLoaded {
		t.Fatal("complete details must be marked loaded")
	}
	if c := pr.Comments[1]; c.Kind != "review" || c.Body != "Code Review summary" || c.Author != "bot" || !c.CreatedAt.Equal(parseTime("2026-10-14T12:40:53Z")) {
		t.Fatalf("review body = %#v", c)
	}
	if c := pr.Comments[2]; c.Kind != "inline" || c.Path != "roles.tf" || c.Line != 291 || c.OriginalLine != 290 || c.Side != "RIGHT" || c.Author != "bot[bot]" || c.Body != "Inline finding" || !c.CreatedAt.Equal(parseTime("2026-10-14T12:40:53Z")) {
		t.Fatalf("inline comment = %#v", c)
	}
	if c := pr.Comments[3]; c.Line != 0 || c.OriginalLine != 10 || c.Side != "LEFT" || c.Body != "Outdated reply" {
		t.Fatalf("outdated reply = %#v", c)
	}
	if c := pr.Comments[4]; c.Line != 0 || c.OriginalLine != 0 || c.Path != "file.tf" {
		t.Fatalf("file comment = %#v", c)
	}
	calls, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], ",reviews,") || strings.Contains(lines[0], ",comments,") || lines[1] != "api repos/owner/repo/issues/7/comments?per_page=100 --paginate --slurp" || lines[2] != "api repos/owner/repo/pulls/7/comments?per_page=100 --paginate --slurp" || !strings.HasPrefix(lines[3], "api graphql ") {
		t.Fatalf("gh calls = %q, want reviews field and paginated inline endpoint", calls)
	}
}

func TestGetPRSurfacesInlineCommentErrors(t *testing.T) {
	for _, tc := range []struct{ name, command, want string }{
		{"network", "printf 'rate limit exceeded' >&2; exit 1", "rate limit exceeded"},
		{"invalid JSON", "printf 'invalid'", "parse gh review comments"},
		{"missing pages", "printf '[]'", "parse gh review comments"},
		{"null page", "printf '[[],null]'", "parse gh review comments"},
		{"null comment", "printf '[[null]]'", "parse gh review comments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "gh")
			script := "#!/bin/sh\n" + emptyReviewTimelineScript() + "case \"$*\" in\npr*) printf '{\"number\":7}';;\n*issues/7/comments*) printf '[[]]';;\n*) " + tc.command + ";;\nesac\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			pr, err := (&GHProvider{Bin: bin}).GetPR(context.Background(), "owner/repo", 7)
			if err == nil || !strings.Contains(err.Error(), tc.want) || pr.DetailsLoaded {
				t.Fatalf("GetPR = %#v, %v, want surfaced error %q and no loaded details", pr, err, tc.want)
			}
		})
	}
}

func TestCIStatusUsesCheckResults(t *testing.T) {
	for _, tc := range []struct{ rollup, want string }{
		{`[{"__typename":"CheckRun","name":"error handling","conclusion":"SUCCESS"}]`, "passing"},
		{`[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"TIMED_OUT"}]`, "failing"},
		{`[{"__typename":"CheckRun","name":"build","status":"IN_PROGRESS","completedAt":null},{"__typename":"CheckRun","name":"test","conclusion":"CANCELLED"}]`, "failing"},
		{`[{"__typename":"StatusContext","context":"ci","state":"EXPECTED"},{"__typename":"CheckRun","name":"build","conclusion":"SUCCESS"}]`, "pending"},
		{`[{"__typename":"CheckRun","name":"test","status":"WAITING","completedAt":null}]`, "pending"},
		{`[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"WEIRD"}]`, "unknown"},
		{`[]`, "unknown"},
	} {
		if got := (ghPR{StatusCheckRollup: []byte(tc.rollup)}).toModel("owner/repo").CIStatus; got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.rollup, got, tc.want)
		}
	}
}

func TestHostQualifiedRepositoryRESTCalls(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gh")
	script := "#!/bin/sh\n" + emptyReviewTimelineScript() + `case "$*" in
  "pr view 7 --repo git.example.com/o/r "*) printf '{"number":7}' ;;
  "api repos/o/r/issues/7/comments?per_page=100 "*|"api repos/o/r/pulls/7/comments?per_page=100 "*) response='[[]]' ;;
  "api repos/o/r/commits/abc "*|"api repos/o/r/contents/main.go?ref=abc "*) response=file ;;
  *) echo "$*" >&2; exit 1 ;;
esac
if [ "$1" = api ]; then
  case "$*" in *"--hostname git.example.com"*) printf '%s' "$response" ;; *) exit 2 ;; esac
fi
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := &GHProvider{Bin: bin}
	const repo = "git.example.com/o/r"
	if _, err := p.GetPR(t.Context(), repo, 7); err != nil {
		t.Error(err)
	}
	if _, err := p.GetCommitDiff(t.Context(), repo, "abc"); err != nil {
		t.Error(err)
	}
	if _, err := p.GetFileContent(t.Context(), repo, "main.go", "abc"); err != nil {
		t.Error(err)
	}
}

func TestParseChecksFromRollup(t *testing.T) {
	raw := []byte(`[
		{"__typename":"CheckRun","name":"Check tflint","workflowName":"check-tflint","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-10-29T16:25:39Z","completedAt":"2026-10-29T16:27:17Z","detailsUrl":"https://example/run"},
		{"__typename":"StatusContext","context":"atlantis/plan: sso-sso","state":"SUCCESS","startedAt":"2026-10-29T16:31:14Z","targetUrl":"https://atlantis.example/jobs/abc"}
	]`)
	checks, _ := decodeChecks(raw)
	if len(checks) != 2 {
		t.Fatalf("decodeChecks returned %d checks, want 2: %#v", len(checks), checks)
	}
	run := checks[0]
	if run.Name != "Check tflint" || run.WorkflowName != "check-tflint" || run.State != "SUCCESS" || run.Context != "" || run.URL != "https://example/run" || run.StartedAt.IsZero() || run.CompletedAt.IsZero() {
		t.Fatalf("CheckRun = %#v", run)
	}
	status := checks[1]
	if status.Name != "atlantis/plan: sso-sso" || status.Context != "atlantis/plan: sso-sso" || status.State != "SUCCESS" || status.URL != "https://atlantis.example/jobs/abc" || status.StartedAt.IsZero() {
		t.Fatalf("StatusContext = %#v", status)
	}
	for _, empty := range [][]byte{nil, []byte("null")} {
		got, _ := decodeChecks(empty)
		if got == nil || len(got) != 0 {
			t.Fatalf("decodeChecks(%q) = %#v, want non-nil empty slice", empty, got)
		}
	}
}

func TestParseChecksNormalizesStates(t *testing.T) {
	raw := []byte(`[
		{"__typename":"CheckRun","name":"a","status":"COMPLETED","conclusion":"SKIPPED"},
		{"__typename":"CheckRun","name":"b","status":"COMPLETED","conclusion":""},
		{"__typename":"CheckRun","name":"c","status":"IN_PROGRESS","conclusion":""},
		{"__typename":"CheckRun","name":"d","status":"COMPLETED","conclusion":"TIMED_OUT"},
		{"__typename":"CheckRun","name":"e","status":"COMPLETED","conclusion":"WEIRD"},
		{"__typename":"StatusContext","context":"f","state":"EXPECTED"},
		{"__typename":"StatusContext","context":"g","state":"ERROR"},
		{"__typename":"StatusContext","context":"h","state":"pending"},
		{"__typename":"StatusContext","context":"i","state":"FAILURE"}
	]`)
	want := []string{"SUCCESS", "SUCCESS", "PENDING", "FAILURE", "", "EXPECTED", "ERROR", "PENDING", "FAILURE"}
	checks, _ := decodeChecks(raw)
	if len(checks) != len(want) {
		t.Fatalf("decodeChecks returned %d checks, want %d", len(checks), len(want))
	}
	for i, w := range want {
		if checks[i].State != w {
			t.Errorf("check %q state = %q, want %q", checks[i].Name, checks[i].State, w)
		}
	}
}
