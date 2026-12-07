package dashboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
)

func testModel() *model {
	m := newModel(context.Background(), Options{
		Load:       func(context.Context) ([]gitexec.Status, error) { return fixtureRows(), nil },
		Fetch:      func(context.Context, string) error { return nil },
		ConfigPath: "/config/gwm/config.json",
		Version:    "test",
	})
	m.rows = fixtureRows()
	return m
}

func fixtureRows() []gitexec.Status {
	return []gitexec.Status{
		{Path: "/repos/alpha", Name: "alpha", Branch: "main", Head: strings.Repeat("a", 40), Upstream: "origin/main"},
		{Path: "/repos/beta", Name: "beta", Branch: "feature", Head: strings.Repeat("b", 40), Staged: 2, Modified: 1, Untracked: 3, Stash: 2, Ahead: 2, Behind: 1, Upstream: "origin/feature"},
		{Path: "/repos/gamma", Name: "gamma", Error: "repository no longer exists"},
	}
}

func key(name string) tea.KeyPressMsg {
	switch name {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+u":
		return tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r, _ := utf8.DecodeRuneInString(name)
	return tea.KeyPressMsg{Code: r, Text: name}
}

func press(m *model, name string) tea.Cmd {
	_, cmd := m.Update(key(name))
	return cmd
}

func TestKeyboardNavigationAndDetails(t *testing.T) {
	m := testModel()
	press(m, "down")
	if m.selectedPath() != "/repos/beta" {
		t.Fatal("down did not select next repository")
	}
	press(m, "j")
	press(m, "down")
	if m.selected != 2 {
		t.Fatal("selection should stop at the last repository")
	}
	press(m, "tab")
	if m.selected != 0 {
		t.Fatal("Tab did not wrap selection")
	}
	press(m, "shift+tab")
	if m.selected != 2 {
		t.Fatal("Shift+Tab did not wrap selection")
	}
	press(m, "home")
	press(m, "pgdown")
	if m.selected != 2 {
		t.Fatal("PageDown did not move down a page")
	}
	press(m, "pgup")
	if m.selected != 0 {
		t.Fatal("PageUp did not move up a page")
	}
	press(m, "end")
	press(m, "k")
	press(m, "up")
	press(m, "enter")
	if !m.detail || !strings.Contains(m.View().Content, "Repository details") {
		t.Fatal("Enter did not open repository details")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	press(m, "end")
	if m.detailStart == 0 {
		t.Fatal("details did not scroll to end")
	}
	press(m, "home")
	press(m, "down")
	press(m, "up")
	press(m, "pgdown")
	press(m, "pgup")
	if m.detailStart != 0 {
		t.Fatal("detail scroll did not return to top")
	}
	press(m, "tab")
	if m.selectedPath() != "/repos/beta" {
		t.Fatal("Tab did not change repository from details")
	}
	press(m, "shift+tab")
	press(m, "esc")
	if m.detail || m.selectedPath() != "/repos/alpha" {
		t.Fatal("Esc did not return to the selected repository")
	}
}

func TestSearchAndDirtyFilter(t *testing.T) {
	m := testModel()
	press(m, "down")
	press(m, "d")
	if len(m.filtered()) != 2 || m.selectedPath() != "/repos/beta" {
		t.Fatal("changed filter must include errors and preserve selected repository")
	}
	press(m, "/")
	press(m, "FEATURE")
	if len(m.filtered()) != 1 || m.selectedPath() != "/repos/beta" {
		t.Fatal("search should match branch names without case sensitivity")
	}
	press(m, "enter")
	if m.searching || m.query != "FEATURE" {
		t.Fatal("Enter should apply the query")
	}
	press(m, "esc")
	if len(m.filtered()) != 2 || m.query != "" {
		t.Fatal("Esc should clear the applied query")
	}
	press(m, "/")
	press(m, "é")
	press(m, "backspace")
	if m.query != "" {
		t.Fatal("Backspace must remove one Unicode character")
	}
	m.Update(tea.PasteMsg{Content: "\nbeta\r\t"})
	if m.query != "beta" || len(m.filtered()) != 1 {
		t.Fatal("pasted search should ignore control characters")
	}
	press(m, "ctrl+u")
	press(m, "does-not-exist")
	if !strings.Contains(m.View().Content, "No repositories match") {
		t.Fatal("missing no-match state")
	}
	press(m, "q")
	if !m.searching || !strings.HasSuffix(m.query, "q") {
		t.Fatal("q should remain searchable while typing")
	}
	press(m, "esc")
	press(m, "d")
	if len(m.filtered()) != 3 || m.searching {
		t.Fatal("clearing filters should restore all repositories")
	}
}

func TestRefreshPreservesSelectionRejectsStaleAndRetainsDataOnError(t *testing.T) {
	m := testModel()
	press(m, "down")
	cmd := press(m, "r")
	if cmd == nil || !m.loading || press(m, "r") != nil {
		t.Fatal("refresh should be asynchronous and not start duplicate loads")
	}
	m.Update(loadedMsg{id: m.loadID - 1, rows: nil, err: errors.New("stale")})
	if !m.loading || len(m.rows) != 3 || m.loadError != "" {
		t.Fatal("stale load result changed state")
	}
	rows := fixtureRows()
	m.Update(loadedMsg{id: m.loadID, rows: []gitexec.Status{rows[1], rows[2], rows[0]}})
	if m.loading || m.selected != 0 || m.selectedPath() != "/repos/beta" {
		t.Fatal("refresh did not preserve selected path after reordering")
	}
	press(m, "r")
	m.Update(loadedMsg{id: m.loadID, err: errors.New("cannot read config")})
	if m.loading || len(m.rows) != 3 || !strings.Contains(m.View().Content, "Load failed") {
		t.Fatal("failed refresh should retain cached data and show error")
	}
}

func TestFetchIsExplicitAndRefreshesAfterCompletion(t *testing.T) {
	for _, fetchErr := range []error{nil, errors.New("remote unavailable")} {
		t.Run(map[bool]string{true: "failure", false: "success"}[fetchErr != nil], func(t *testing.T) {
			m := testModel()
			var fetched string
			m.opts.Fetch = func(_ context.Context, path string) error { fetched = path; return fetchErr }
			load := m.Init()
			if press(m, "f") != nil || fetched != "" {
				t.Fatal("fetch must be disabled during load")
			}
			m.Update(load())
			press(m, "down")
			cmd := press(m, "f")
			if cmd == nil || !m.fetching || fetched != "" {
				t.Fatal("fetch should start only when its async command runs")
			}
			if press(m, "r") != nil || press(m, "f") != nil {
				t.Fatal("refresh/fetch must not overlap an active fetch")
			}
			press(m, "down")
			_, refresh := m.Update(cmd())
			if fetched != "/repos/beta" || m.fetching || !m.loading || refresh == nil {
				t.Fatal("fetch must capture its original target and refresh after finishing")
			}
			m.Update(refresh())
			view := m.View().Content
			if fetchErr != nil && !strings.Contains(view, "Fetch failed: remote unavailable") {
				t.Fatal("fetch failure is missing")
			}
			if fetchErr == nil && !strings.Contains(view, "Fetched /repos/beta.") {
				t.Fatal("fetch success is missing")
			}
		})
	}
}

func TestHelpAndEmptyStates(t *testing.T) {
	m := testModel()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	press(m, "?")
	if !m.help || !strings.Contains(m.View().Content, "Keyboard help") {
		t.Fatal("help did not open")
	}
	for _, k := range []string{"down", "up", "tab", "shift+tab", "pgdown", "pgup", "end"} {
		press(m, k)
	}
	if m.helpStart == 0 || !strings.Contains(m.View().Content, "Config:") {
		t.Fatal("help did not scroll to bottom")
	}
	press(m, "home")
	if m.helpStart != 0 {
		t.Fatal("help Home did not return to top")
	}
	press(m, "esc")
	if m.help {
		t.Fatal("help did not close")
	}
	m.rows = nil
	if !strings.Contains(m.View().Content, "No repositories registered") {
		t.Fatal("empty workspace guidance is missing")
	}
	if press(m, "f") != nil {
		t.Fatal("fetch must be disabled for empty workspace")
	}
	press(m, "enter")
	if m.detail {
		t.Fatal("empty workspace should not open details")
	}
	cmd := m.Init()
	if !strings.Contains(m.View().Content, "Reading registered repositories") {
		t.Fatal("initial loading state is missing")
	}
	_ = cmd
	m.Update(loadedMsg{id: m.loadID, err: errors.New("malformed config")})
	if !strings.Contains(m.View().Content, "Cannot read workspace") {
		t.Fatal("initial error state is missing")
	}
}

func TestTerminalDimensionsAndUntrustedText(t *testing.T) {
	m := testModel()
	m.opts.Version = "test\x1b[31m"
	m.opts.ConfigPath = "/tmp/config\nmalicious\x1b[2J.json"
	m.rows[0].Name = "项目-😀-" + strings.Repeat("long", 40) + "\x1b[31m"
	m.rows[0].Path = "/tmp/" + strings.Repeat("目录", 60) + "\nfile\x1b[2J"
	m.rows[0].Branch = strings.Repeat("branch", 15)
	m.rows[0].Upstream = "origin/main\twrong"
	m.rows[0].Error = "fatal:\x1b[2J\nerror"
	for _, dimensions := range [][2]int{{1, 1}, {10, 4}, {40, 12}, {60, 20}, {80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: dimensions[0], Height: dimensions[1]})
		for _, mode := range []string{"table", "detail", "help"} {
			m.detail, m.help = mode == "detail", mode == "help"
			view := m.View().Content
			lines := strings.Split(view, "\n")
			if len(lines) > dimensions[1] {
				t.Fatalf("%s %v: %d lines exceed height", mode, dimensions, len(lines))
			}
			for _, line := range lines {
				if width := ansi.StringWidth(line); width > dimensions[0] {
					t.Fatalf("%s %v: line width %d exceeds terminal: %q", mode, dimensions, width, line)
				}
			}
			if strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b[31m") || strings.Contains(view, "\t") {
				t.Fatalf("%s %v: untrusted terminal controls escaped sanitization", mode, dimensions)
			}
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	allDetails := strings.Join(m.detailLines(), "")
	if !strings.Contains(allDetails, `\nfile\x1b[2J`) || !strings.Contains(allDetails, `fatal:\x1b[2J\nerror`) {
		t.Fatal("scrollable details must retain complete sanitized paths and errors")
	}
}

func TestNoColorRetainsVisibleSelection(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	m := testModel()
	view := m.View().Content
	if strings.Contains(view, "\x1b[") || !strings.Contains(view, "> alpha") {
		t.Fatal("NO_COLOR should disable styling and keep the selection marker")
	}
}

func TestQuitCancelsBackgroundCommands(t *testing.T) {
	for _, action := range []string{"load", "fetch"} {
		t.Run(action, func(t *testing.T) {
			m := testModel()
			started := make(chan struct{})
			finished := make(chan struct{})
			wait := func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				close(finished)
				return ctx.Err()
			}
			var cmd tea.Cmd
			if action == "load" {
				m.opts.Load = func(ctx context.Context) ([]gitexec.Status, error) { return nil, wait(ctx) }
				cmd = m.Init()
			} else {
				m.opts.Fetch = func(ctx context.Context, _ string) error { return wait(ctx) }
				cmd = press(m, "f")
			}
			go cmd()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("background operation did not start")
			}
			quit := press(m, "ctrl+c")
			if quit == nil {
				t.Fatal("Ctrl+C must quit during background operations")
			}
			if _, ok := quit().(tea.QuitMsg); !ok {
				t.Fatal("Ctrl+C did not send quit message")
			}
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("quit did not cancel background operation")
			}
		})
	}
}
