package tui

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/senilio/zappr/internal/config"
	"github.com/senilio/zappr/internal/model"
)

type copyURLPrompt struct {
	prURL, itemURL, itemLabel string
	itemSelected              bool
}

func webURL(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	return u
}

func appendURLPath(base, segment string) string {
	u := webURL(base)
	if u == nil {
		return ""
	}
	escaped := strings.TrimRight(u.EscapedPath(), "/") + "/" + url.PathEscape(segment)
	path, err := url.PathUnescape(escaped)
	if err != nil {
		return ""
	}
	u.Path, u.RawPath = path, escaped
	u.Fragment, u.RawFragment, u.RawQuery, u.ForceQuery = "", "", "", false
	return u.String()
}

func fileDiffURL(base, path string) string {
	u := webURL(base)
	if u == nil || path == "" {
		return ""
	}
	u.Fragment = fmt.Sprintf("diff-%x", sha256.Sum256([]byte(path)))
	u.RawFragment = ""
	return u.String()
}

func (m *Model) copyURLChoice(pr model.PullRequest) (string, copyURLPrompt) {
	base := prURL(pr)
	if webURL(base) == nil {
		return "", copyURLPrompt{}
	}
	if m.focus == FocusInbox || (m.focus == FocusDiff && m.descriptionShown()) {
		return base, copyURLPrompt{}
	}

	var preference config.CopyURLTarget
	var label string
	switch m.summaryMode {
	case SummaryModeFiles:
		preference, label = m.cfg.CopyURL.Files, "File URL"
	case SummaryModeCommits:
		preference, label = m.cfg.CopyURL.Commits, "Commit URL"
	case SummaryModeComments:
		preference, label = m.cfg.CopyURL.Comments, "Comment URL"
	default:
		return base, copyURLPrompt{}
	}
	if preference == config.CopyURLPR || preference == "" {
		return base, copyURLPrompt{}
	}
	// A command opened before a refresh can still target its original PR.
	// Only use the live pane's item when it belongs to that PR.
	if current, ok := m.current(); !ok || keyForPR(current) != keyForPR(pr) {
		return base, copyURLPrompt{}
	}
	item := m.focusedItemURL(pr, base)
	if item == "" {
		return base, copyURLPrompt{}
	}
	if preference == config.CopyURLAsk {
		return "", copyURLPrompt{prURL: base, itemURL: item, itemLabel: label}
	}
	return item, copyURLPrompt{}
}

func (m Model) handleCopyURLKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "j", "down":
		m.copyPrompt.itemSelected = true
	case "k", "up":
		m.copyPrompt.itemSelected = false
	case "enter":
		url := m.copyPrompt.prURL
		if m.copyPrompt.itemSelected {
			url = m.copyPrompt.itemURL
		}
		m.copyPrompt = copyURLPrompt{}
		return m, copyPRURLCmd(url)
	case "esc":
		m.copyPrompt = copyURLPrompt{}
	}
	return m, nil
}

func (m Model) copyURLPanel(compact bool) string {
	prCursor, itemCursor := "› ", "  "
	if m.copyPrompt.itemSelected {
		prCursor, itemCursor = itemCursor, prCursor
	}
	title := m.theme.Styles.Title.Render("Copy URL")
	choices := prCursor + "PR URL\n" + itemCursor + m.copyPrompt.itemLabel
	if compact {
		return title + "\n" + choices
	}
	return title + "\n\n" + choices + "\n\n" +
		m.theme.Styles.Muted.Render("j/k select  enter copy  esc cancel")
}

func (m *Model) focusedItemURL(pr model.PullRequest, base string) string {
	if m.summaryMode == SummaryModeComments {
		return m.activityCopyURL()
	}
	if m.focus == FocusDiff {
		if path, oid, ok := m.visibleDiffTarget(); ok {
			fileBase := appendURLPath(base, "files")
			if oid != "" {
				fileBase = commitPageURL(base, oid)
			}
			return fileDiffURL(fileBase, path)
		}
		return ""
	}
	switch m.summaryMode {
	case SummaryModeFiles:
		if m.fileIndex >= 0 && m.fileIndex < len(pr.Files) {
			return fileDiffURL(appendURLPath(base, "files"), pr.Files[m.fileIndex].Path)
		}
	case SummaryModeCommits:
		commits := newestCommits(pr.Commits)
		if m.commitIndex >= 0 && m.commitIndex < len(commits) && commits[m.commitIndex].OID != "" {
			return commitPageURL(base, commits[m.commitIndex].OID)
		}
	}
	return ""
}

func commitPageURL(base, oid string) string {
	return appendURLPath(appendURLPath(base, "commits"), oid)
}

func (m Model) activityCopyURL() string {
	if entry, ok := m.selectedActivity(); ok {
		if u := webURL(entry.URL); u != nil {
			return u.String()
		}
	}
	return ""
}

func (m *Model) visibleDiffTarget() (path, commitOID string, ok bool) {
	if !m.diffEnabled || m.readerContentActive() || m.diffPlaceholder() != "" {
		return "", "", false
	}
	if m.diffMode == DiffModeFile {
		pr, ok := m.current()
		if ok && m.fileIndex >= 0 && m.fileIndex < len(pr.Files) {
			path = pr.Files[m.fileIndex].Path
		}
		return path, "", path != ""
	}
	starts := m.diffFileStarts
	if m.summaryMode == SummaryModeCommits {
		starts, commitOID = m.commitFileStarts, m.commitDiffKey
	}
	if m.activeSideDiff() {
		starts = m.sideFileStarts
	} else if m.summaryMode != SummaryModeCommits {
		if file, ok := m.displayedPRDiffFile(); ok {
			return file.Path, "", file.Path != ""
		}
	}
	if len(starts) == 0 {
		return "", "", false
	}
	width := m.diffContentWidth(m.paneInnerWidth(m.diffPaneOuterWidth(), FocusDiff))
	layout := m.diffPane(width)
	row := m.diffVP.YOffset()
	if row < 0 || row >= len(layout.renderedRows) {
		return "", "", false
	}
	renderedRow := layout.renderedRows[row]
	for i := len(starts) - 1; i >= 0; i-- {
		if renderedRow >= starts[i].row {
			return starts[i].path, commitOID, starts[i].path != ""
		}
	}
	return "", "", false
}
