package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/senilio/zappr/internal/app"
	"github.com/senilio/zappr/internal/cache"
	"github.com/senilio/zappr/internal/config"
	"github.com/senilio/zappr/internal/github"
	"github.com/senilio/zappr/internal/tui"
)

var Version = "dev"

func Run(args []string) (err error) {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		return usage()
	}
	if args[0] == "version" || args[0] == "--version" || args[0] == "-v" {
		fmt.Printf("zappr %s\n", Version)
		return nil
	}
	if args[0] == "config" {
		return runConfig(args[1:])
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var run func(*app.App, []string) error
	switch args[0] {
	case "doctor":
		return runDoctor(cfg)
	case "watch":
		run = func(a *app.App, args []string) error { return runWatch(a, cfg, args) }
	case "inbox":
		run = runInbox
	case "approve":
		run = runApprove
	case "cache":
		run = runCache
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usageText())
	}
	zappr, closeCache, err := newApp(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := closeCache(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close cache: %w", closeErr))
		}
	}()
	return run(zappr, args[1:])
}

func newApp(cfg config.Config) (*app.App, func() error, error) {
	gh := github.NewGHProvider()
	store, err := cache.OpenSQLite(cfg.Cache.Path)
	if err != nil {
		return nil, nil, err
	}
	return app.New(gh, store), store.Close, nil
}

func runWatch(zappr *app.App, cfg config.Config, args []string) error {
	repo, err := requireRepo(args)
	if err != nil {
		return err
	}
	m, err := tui.New(zappr, repo, cfg.Refresh.Interval.Duration(), cfg.Theme, cfg)
	if err != nil {
		return err
	}
	program := tea.NewProgram(m, tea.WithFilter(tui.FilterMouseWheel))
	_, err = program.Run()
	return err
}

func runInbox(zappr *app.App, args []string) error {
	repo, err := requireRepo(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	prs, err := zappr.Refresh(ctx, repo, false)
	if err != nil {
		return err
	}
	for _, pr := range prs {
		fmt.Printf("%-12s #%d %-8s %s\n", pr.Repo, pr.Number, pr.CIStatus, pr.Title)
	}
	return nil
}

func runApprove(zappr *app.App, args []string) error {
	repo, number, err := parsePRRef(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return zappr.Approve(ctx, repo, number, "")
}

func runConfig(args []string) error {
	path, err := config.DefaultConfigPath()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		fmt.Println(path)
		return nil
	}
	switch args[0] {
	case "path":
		fmt.Println(path)
		return nil
	case "init":
		created, err := config.Init(false)
		if err != nil {
			return err
		}
		fmt.Printf("created %s\n", created)
		return nil
	default:
		return fmt.Errorf("unknown config command %q", args[0])
	}
}

func runCache(zappr *app.App, args []string) error {
	if len(args) == 0 || args[0] == "status" {
		prs, err := zappr.Cache.List()
		if err != nil {
			return fmt.Errorf("read cache: %w", err)
		}
		fmt.Printf("path: %s\n", zappr.Cache.Path())
		fmt.Printf("pull_requests: %d\n", len(prs))
		return nil
	}
	if args[0] == "clear" {
		if err := zappr.Cache.Clear(); err != nil {
			return err
		}
		fmt.Println("cache cleared")
		return nil
	}
	return fmt.Errorf("unknown cache command %q", args[0])
}

func runDoctor(cfg config.Config) error {
	checks := []struct {
		name string
		err  error
	}{
		{name: "gh installed", err: commandExists("gh")},
		{name: "gh authenticated", err: runQuiet("gh", "auth", "status")},
		{name: "cache writable", err: cache.PrepareFile(cfg.Cache.Path)},
	}
	failed := false
	for _, check := range checks {
		if check.err != nil {
			failed = true
			fmt.Printf("FAIL %s: %v\n", check.name, check.err)
			continue
		}
		fmt.Printf("OK   %s\n", check.name)
	}
	if failed {
		return fmt.Errorf("doctor found failures")
	}
	return nil
}

func commandExists(name string) error {
	_, err := exec.LookPath(name)
	return err
}

func runQuiet(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	return cmd.Run()
}

func validRepo(repo string) bool {
	// gh also accepts a hostname before the owner.
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || len(parts) > 3 || strings.Contains(repo, "#") || strings.IndexFunc(repo, unicode.IsSpace) >= 0 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	return true
}

func requireRepo(args []string) (string, error) {
	if len(args) != 1 || !validRepo(args[0]) {
		return "", errors.New("repo required: owner/repo")
	}
	return args[0], nil
}

func parsePRRef(args []string) (string, int, error) {
	if len(args) != 1 {
		return "", 0, errors.New("PR required: owner/repo#123")
	}
	parts := strings.Split(args[0], "#")
	if len(parts) != 2 || !validRepo(parts[0]) {
		return "", 0, errors.New("PR must be owner/repo#123")
	}
	number, err := strconv.Atoi(parts[1])
	if err != nil || number <= 0 {
		return "", 0, errors.New("PR number must be positive")
	}
	return parts[0], number, nil
}

func usage() error {
	fmt.Print(usageText())
	return nil
}

func usageText() string {
	return `zappr - terminal-first PR inbox

Commands:
  zappr watch owner/repo        open keyboard inbox
  zappr inbox owner/repo        print current inbox
  zappr approve owner/repo#123  approve PR via gh pr review
  zappr config [path|init]      inspect or create config
  zappr cache [status|clear]    inspect or clear local cache
  zappr doctor                  check gh, auth, cache
  zappr version                 print version

Keys:
  up/down navigate  tab focus  enter inspect  a approve, y confirm  c comment  r refresh PR  R refresh inbox  v diff  1/2/3 summary  ? help  q quit
`
}
