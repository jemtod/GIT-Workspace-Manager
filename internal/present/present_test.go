package present

import (
	"strings"
	"testing"
	"unicode"

	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
)

func TestSafeKeepsTextButEscapesTerminalControls(t *testing.T) {
	text := "repo-日本語\t\n\r\x1b[2J\x00\u202e"
	got := Safe(text)
	if !strings.HasPrefix(got, "repo-日本語") {
		t.Fatalf("Unicode name changed: %q", got)
	}
	for _, r := range got {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("terminal control survives: %q", got)
		}
	}
	if !strings.Contains(got, `\x1b[2J`) || !strings.Contains(got, `\n`) || !strings.Contains(got, `\u202e`) {
		t.Fatalf("escaped content lost: %q", got)
	}
	if Safe(got) != got {
		t.Fatal("sanitization is not idempotent")
	}
}

func TestStatusStatesAndBranch(t *testing.T) {
	for _, tc := range []struct {
		status gitexec.Status
		state  string
	}{
		{gitexec.Status{}, "clean"},
		{gitexec.Status{Staged: 1}, "changed"},
		{gitexec.Status{Untracked: 1}, "changed"},
		{gitexec.Status{Conflicts: 1, Modified: 2}, "conflict"},
		{gitexec.Status{Error: "missing", Conflicts: 1}, "error"},
	} {
		if got := State(tc.status); got != tc.state {
			t.Fatalf("State(%+v)=%s; want %s", tc.status, got, tc.state)
		}
	}
	if Branch(gitexec.Status{Detached: true, Head: "123456789abcdef"}) != "detached@12345678" {
		t.Fatal("detached commit missing")
	}
	if Branch(gitexec.Status{Branch: "main", Unborn: true}) != "main (new)" {
		t.Fatal("unborn state missing")
	}
	if Sync(gitexec.Status{Ahead: 1, Behind: 2}) != "-" {
		t.Fatal("must not claim tracking state without upstream")
	}
	if Sync(gitexec.Status{Upstream: "origin/main", UpstreamGone: true}) != "gone" {
		t.Fatal("missing tracking ref must not appear synchronized")
	}
}
