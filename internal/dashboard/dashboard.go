package dashboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
	"github.com/jemtod/GIT-Workspace-Manager/internal/present"
)

type Options struct {
	Load       func(context.Context) ([]gitexec.Status, error)
	Fetch      func(context.Context, string) error
	ConfigPath string
	Version    string
}

func Run(ctx context.Context, in *os.File, out io.Writer, opts Options) error {
	if opts.Load == nil || opts.Fetch == nil {
		return errors.New("dashboard requires load and fetch handlers")
	}
	if in == nil || out == nil {
		return errors.New("dashboard requires terminal input and output")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, opts)
	_, err := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out), tea.WithContext(ctx)).Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type loadedMsg struct {
	id   uint64
	rows []gitexec.Status
	err  error
}

type fetchedMsg struct {
	path string
	err  error
}

type model struct {
	ctx         context.Context
	opts        Options
	rows        []gitexec.Status
	selected    int
	width       int
	height      int
	styled      bool
	loading     bool
	fetching    bool
	loadID      uint64
	loadError   string
	notice      string
	query       string
	searching   bool
	dirtyOnly   bool
	detail      bool
	detailStart int
	help        bool
	helpStart   int
	cancelLoad  context.CancelFunc
	cancelFetch context.CancelFunc
}

func newModel(ctx context.Context, opts Options) *model {
	_, noColor := os.LookupEnv("NO_COLOR")
	return &model{ctx: ctx, opts: opts, width: 80, height: 24, styled: !noColor}
}

func (m *model) Init() tea.Cmd { return m.beginLoad() }

func (m *model) beginLoad() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	m.loadID++
	id := m.loadID
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelLoad = cancel
	load := m.opts.Load
	return func() tea.Msg {
		defer cancel()
		rows, err := load(ctx)
		return loadedMsg{id: id, rows: rows, err: err}
	}
}

func (m *model) beginFetch() tea.Cmd {
	rows := m.filtered()
	if m.loading || m.fetching || len(rows) == 0 {
		return nil
	}
	path := rows[m.selected].Path
	m.fetching = true
	m.notice = "Fetching " + path + "..."
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancelFetch = cancel
	fetch := m.opts.Fetch
	return func() tea.Msg {
		defer cancel()
		return fetchedMsg{path: path, err: fetch(ctx, path)}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(1, msg.Width)
		m.height = max(1, msg.Height)
		m.clampScroll()
	case loadedMsg:
		if msg.id != m.loadID {
			return m, nil
		}
		previous := m.selectedPath()
		m.loading = false
		m.loadError = ""
		if msg.err != nil {
			m.loadError = msg.err.Error()
		}
		if msg.err == nil || len(msg.rows) > 0 {
			m.rows = msg.rows
		}
		m.keepSelection(previous)
		m.clampScroll()
	case fetchedMsg:
		m.fetching = false
		if msg.err != nil {
			m.notice = "Fetch failed: " + msg.err.Error()
		} else {
			m.notice = "Fetched " + msg.path + "."
		}
		return m, m.beginLoad()
	case tea.PasteMsg:
		if m.searching {
			previous := m.selectedPath()
			m.appendQuery(msg.Content)
			m.keepSelection(previous)
		}
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := key.String()
	if k == "ctrl+c" || (!m.searching && k == "q") {
		if m.cancelLoad != nil {
			m.cancelLoad()
		}
		if m.cancelFetch != nil {
			m.cancelFetch()
		}
		return m, tea.Quit
	}
	if m.searching {
		previous := m.selectedPath()
		switch k {
		case "esc":
			m.searching, m.query = false, ""
		case "enter":
			m.searching = false
		case "backspace", "ctrl+h":
			if len(m.query) > 0 {
				_, n := utf8.DecodeLastRuneInString(m.query)
				m.query = m.query[:len(m.query)-n]
			}
		case "ctrl+u":
			m.query = ""
		default:
			if key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0 {
				m.appendQuery(key.Text)
			}
		}
		m.keepSelection(previous)
		return m, nil
	}
	if m.help {
		switch k {
		case "esc", "?":
			m.help = false
		case "down", "j", "tab":
			m.helpStart++
		case "up", "k", "shift+tab":
			m.helpStart--
		case "pgdown":
			m.helpStart += max(1, m.height-4)
		case "pgup":
			m.helpStart -= max(1, m.height-4)
		case "home":
			m.helpStart = 0
		case "end":
			m.helpStart = len(m.helpLines())
		}
		m.clampScroll()
		return m, nil
	}
	if m.detail {
		switch k {
		case "up", "k":
			m.detailStart--
		case "down", "j":
			m.detailStart++
		case "pgup":
			m.detailStart -= max(1, m.height-4)
		case "pgdown":
			m.detailStart += max(1, m.height-4)
		case "home":
			m.detailStart = 0
		case "end":
			m.detailStart = len(m.detailLines())
		case "esc", "enter":
			m.detail = false
		case "tab":
			m.moveSelection(1, true)
		case "shift+tab":
			m.moveSelection(-1, true)
		default:
			return m.handleAction(k)
		}
		m.clampScroll()
		return m, nil
	}
	switch k {
	case "up", "k":
		m.moveSelection(-1, false)
	case "down", "j":
		m.moveSelection(1, false)
	case "tab":
		m.moveSelection(1, true)
	case "shift+tab":
		m.moveSelection(-1, true)
	case "pgup":
		m.moveSelection(-m.tableCapacity(), false)
	case "pgdown":
		m.moveSelection(m.tableCapacity(), false)
	case "home":
		m.selected = 0
	case "end":
		m.selected = max(0, len(m.filtered())-1)
	case "enter":
		if len(m.filtered()) > 0 {
			m.detail, m.detailStart = true, 0
		}
	default:
		return m.handleAction(k)
	}
	return m, nil
}

func (m *model) appendQuery(text string) {
	count := utf8.RuneCountInString(m.query)
	for _, r := range text {
		if count >= 512 {
			break
		}
		if !unicode.IsControl(r) {
			m.query += string(r)
			count++
		}
	}
}

func (m *model) handleAction(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "r":
		if !m.fetching {
			m.notice = ""
			return m, m.beginLoad()
		}
	case "f":
		return m, m.beginFetch()
	case "/":
		m.searching, m.detail = true, false
	case "d":
		previous := m.selectedPath()
		m.dirtyOnly = !m.dirtyOnly
		m.keepSelection(previous)
		m.detail = false
	case "esc":
		previous := m.selectedPath()
		m.query = ""
		m.keepSelection(previous)
	case "?":
		m.help, m.helpStart = true, 0
	}
	return m, nil
}

func (m *model) filtered() []gitexec.Status {
	rows := make([]gitexec.Status, 0, len(m.rows))
	query := strings.ToLower(m.query)
	for _, row := range m.rows {
		if m.dirtyOnly && !present.Dirty(row) && row.Error == "" {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(row.Name+"\n"+row.Path+"\n"+row.Branch), query) {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

func (m *model) selectedPath() string {
	rows := m.filtered()
	if m.selected < 0 || m.selected >= len(rows) {
		return ""
	}
	return rows[m.selected].Path
}

func (m *model) keepSelection(path string) {
	rows := m.filtered()
	for i, row := range rows {
		if row.Path == path {
			m.selected = i
			return
		}
	}
	m.selected = min(max(0, m.selected), max(0, len(rows)-1))
	m.detailStart = 0
}

func (m *model) moveSelection(delta int, wrap bool) {
	n := len(m.filtered())
	if n == 0 {
		m.selected = 0
		return
	}
	if wrap {
		m.selected = (m.selected + delta + n) % n
	} else {
		m.selected = min(max(0, m.selected+delta), n-1)
	}
	m.detailStart = 0
}

func (m *model) View() tea.View {
	var lines []string
	switch {
	case m.help:
		lines = m.scrollView("Keyboard help", m.helpLines(), m.helpStart, "j/k scroll  Esc back  q quit")
	case m.detail:
		lines = m.scrollView("Repository details", m.detailLines(), m.detailStart, "j/k scroll  Tab next  Esc back  ? help")
	default:
		lines = m.tableView()
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "…")
	}
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}

func (m *model) header() []string {
	title := "Git Workspace Manager"
	if m.opts.Version != "" {
		title += " " + present.Safe(m.opts.Version)
	}
	changed, failures := 0, 0
	for _, row := range m.rows {
		if present.Dirty(row) {
			changed++
		}
		if row.Error != "" {
			failures++
		}
	}
	filter := "all"
	if m.dirtyOnly {
		filter = "changed + errors"
	}
	search := present.Safe(m.query)
	if m.searching {
		search += "_ (Enter apply, Esc clear)"
	}
	return []string{
		title,
		fmt.Sprintf("%d repos  %d changed  %d errors", len(m.rows), changed, failures),
		"Filter: " + filter + " | Search: " + search,
		"",
	}
}

func (m *model) statusLine() string {
	message := m.notice
	if m.loading {
		message = "Reading local repository status..."
	}
	if m.loadError != "" && !m.loading {
		message = "Load failed: " + m.loadError + " (r to retry)"
	}
	if message == "" {
		message = "Sync counts use local remote-tracking refs."
	}
	return present.Safe(message)
}

func (m *model) footer() []string {
	return []string{
		m.statusLine(),
		"j/k move  / search  d changed  r refresh  f fetch",
		"Enter details  ? help  q quit",
	}
}

func (m *model) tableCapacity() int {
	available := m.height - len(m.header()) - len(m.footer())
	summary := 0
	if available >= 10 {
		summary = 5
	} else if available >= 6 {
		summary = 2
	}
	return max(1, available-summary-1)
}

func (m *model) tableView() []string {
	header, footer := m.header(), m.footer()
	available := m.height - len(header) - len(footer)
	if available <= 0 {
		return append([]string{"Git Workspace Manager", "Resize terminal; q quits."}, footer...)
	}
	rows := m.filtered()
	var body []string
	if len(rows) == 0 {
		switch {
		case m.loading:
			body = []string{"Reading registered repositories..."}
		case m.loadError != "" && len(m.rows) == 0:
			body = m.wrapped("Cannot read workspace: " + m.loadError + "\nPress r to retry.")
		case len(m.rows) == 0:
			body = m.wrapped("No repositories registered.\n\nRegister one: gwm add PATH\nConfig: " + m.opts.ConfigPath)
		default:
			body = []string{"No repositories match this filter.", "Esc clears search; d changes the filter."}
		}
	} else {
		columns := tableColumns(m.width)
		headings := make([]string, len(columns))
		for i, col := range columns {
			headings[i] = col.name
		}
		body = append(body, "  "+formatColumns(columns, headings))
		capacity := m.tableCapacity()
		start := min(max(0, m.selected-capacity/2), max(0, len(rows)-capacity))
		end := min(len(rows), start+capacity)
		for i := start; i < end; i++ {
			values := columnValues(columns, rows[i])
			prefix := "  "
			if i == m.selected {
				prefix = "> "
			}
			line := prefix + formatColumns(columns, values)
			if i == m.selected && m.styled {
				line = "\x1b[7m" + line + "\x1b[0m"
			}
			body = append(body, line)
		}
		remaining := available - len(body)
		if remaining >= 2 {
			selected := rows[m.selected]
			summary := []string{"", "Selected: " + present.Safe(selected.Name) + " | " + present.Safe(present.Branch(selected))}
			if remaining >= 5 {
				summary = append(summary,
					"Path: "+present.Safe(selected.Path),
					"Changes: "+present.Changes(selected)+fmt.Sprintf("  stash:%d", selected.Stash),
					"Upstream: "+present.Safe(orDash(selected.Upstream))+"  sync:"+present.Sync(selected),
				)
			}
			if selected.Error != "" {
				summary[len(summary)-1] = "Error: " + present.Safe(selected.Error) + " (Enter for details)"
			}
			body = append(body, summary...)
		}
	}
	if len(body) > available {
		body = body[:available]
	}
	for len(body) < available {
		body = append(body, "")
	}
	return append(append(header, body...), footer...)
}

type column struct {
	name  string
	width int
}

func tableColumns(width int) []column {
	switch {
	case width >= 100:
		flex := width - 54
		return []column{{"Repo", flex / 2}, {"Branch", flex - flex/2}, {"State", 8}, {"Sync", 10}, {"Changes", 20}, {"Stash", 4}}
	case width >= 78:
		flex := width - 26
		return []column{{"Repo", flex / 2}, {"Branch", flex - flex/2}, {"State", 8}, {"Sync", 10}}
	case width >= 56:
		flex := width - 14
		return []column{{"Repo", flex / 2}, {"Branch", flex - flex/2}, {"State", 8}}
	case width >= 32:
		return []column{{"Repo", width - 12}, {"State", 8}}
	default:
		return []column{{"Repo", max(1, width-2)}}
	}
}

func columnValues(columns []column, row gitexec.Status) []string {
	values := make([]string, len(columns))
	for i, col := range columns {
		switch col.name {
		case "Repo":
			values[i] = row.Name
		case "Branch":
			values[i] = present.Branch(row)
		case "State":
			values[i] = present.State(row)
		case "Sync":
			values[i] = present.Sync(row)
		case "Changes":
			values[i] = present.Changes(row)
		case "Stash":
			values[i] = fmt.Sprint(row.Stash)
		}
	}
	return values
}

func formatColumns(columns []column, values []string) string {
	parts := make([]string, len(columns))
	for i, col := range columns {
		value := ansi.Truncate(present.Safe(values[i]), col.width, "…")
		parts[i] = value + strings.Repeat(" ", max(0, col.width-ansi.StringWidth(value)))
	}
	return strings.Join(parts, "  ")
}

func (m *model) detailLines() []string {
	rows := m.filtered()
	if len(rows) == 0 {
		return []string{"No repository selected. Press Esc to return."}
	}
	row := rows[m.selected]
	fields := []string{
		"Repo: " + row.Name,
		"Path: " + row.Path,
		"State: " + present.State(row),
		"Branch: " + present.Branch(row),
		"HEAD: " + orDash(row.Head),
		"Upstream: " + orDash(row.Upstream),
	}
	if row.Error != "" {
		fields = append(fields, "", "Error: "+row.Error, "", "Check that the path still exists and is a Git worktree.", "Press r to retry after fixing the repository.")
	} else {
		tracking := fmt.Sprintf("Ahead: %d | Behind: %d", row.Ahead, row.Behind)
		if row.UpstreamGone {
			tracking = "Upstream tracking ref is missing; ahead/behind unavailable."
		}
		fields = append(fields,
			tracking,
			"Sync counts use local remote-tracking refs.",
			"Press f to fetch remote refs; no merge is performed.",
			"",
			fmt.Sprintf("Staged: %d", row.Staged),
			fmt.Sprintf("Modified: %d", row.Modified),
			fmt.Sprintf("Untracked: %d", row.Untracked),
			fmt.Sprintf("Conflicts: %d", row.Conflicts),
			fmt.Sprintf("Stashes: %d", row.Stash),
		)
	}
	return m.wrappedFields(fields)
}

func (m *model) helpLines() []string {
	return m.wrappedFields([]string{
		"Navigation",
		"Up/Down or j/k: select a repository",
		"Tab / Shift+Tab: next / previous repository",
		"Home / End: first / last repository",
		"PageUp / PageDown: move one page",
		"Enter: open or close full repository details",
		"In details: j/k or PageUp/PageDown scroll; Tab selects the next repository.",
		"",
		"Filters",
		"/: search by repository name, path, or branch",
		"Enter: apply search; Esc: exit and clear search",
		"Backspace: erase a character; Ctrl+U: clear search",
		"d: show changed repositories and errors, or all repositories",
		"",
		"Actions",
		"r: refresh local repository status",
		"f: fetch remote refs for the selected repository",
		"?: open or close this help",
		"Esc: return from details/help, or clear search",
		"q or Ctrl+C: quit (use Ctrl+C while typing a search)",
		"",
		"Reading the table",
		"S: staged | M: modified | ?: untracked | !: conflicts",
		"Sync +N/-N: commits ahead/behind local tracking refs",
		"A dash means no upstream or unavailable status.",
		"gone means the configured upstream tracking ref is missing.",
		"Fetch updates remote-tracking refs. It does not merge or change the working branch.",
		"",
		"Register another repository: gwm add PATH",
		"Config: " + m.opts.ConfigPath,
	})
}

func (m *model) wrapped(text string) []string {
	return m.wrappedFields(strings.Split(text, "\n"))
}

func (m *model) wrappedFields(fields []string) []string {
	var lines []string
	for _, field := range fields {
		lines = append(lines, strings.Split(ansi.Hardwrap(present.Safe(field), max(1, m.width), true), "\n")...)
	}
	return lines
}

func (m *model) scrollView(title string, content []string, start int, hint string) []string {
	header := []string{title, ""}
	footer := []string{m.statusLine(), hint}
	capacity := max(0, m.height-len(header)-len(footer))
	start = min(max(0, start), max(0, len(content)-capacity))
	end := min(len(content), start+capacity)
	body := append([]string(nil), content[start:end]...)
	for len(body) < capacity {
		body = append(body, "")
	}
	if end < len(content) && len(footer) > 0 && m.notice == "" && !m.loading && m.loadError == "" {
		footer[0] = fmt.Sprintf("Lines %d-%d of %d; scroll for more.", start+1, end, len(content))
	}
	return append(append(header, body...), footer...)
}

func (m *model) clampScroll() {
	capacity := max(0, m.height-4)
	m.detailStart = min(max(0, m.detailStart), max(0, len(m.detailLines())-capacity))
	m.helpStart = min(max(0, m.helpStart), max(0, len(m.helpLines())-capacity))
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
