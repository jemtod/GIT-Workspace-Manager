package present

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
)

func Safe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			if r < 256 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func State(s gitexec.Status) string {
	switch {
	case s.Error != "":
		return "error"
	case s.Conflicts > 0:
		return "conflict"
	case Dirty(s):
		return "changed"
	default:
		return "clean"
	}
}

func Dirty(s gitexec.Status) bool {
	return s.Staged+s.Modified+s.Untracked+s.Conflicts > 0
}

func Branch(s gitexec.Status) string {
	if s.Error != "" {
		return "-"
	}
	if s.Detached {
		head := s.Head
		if len(head) > 8 {
			head = head[:8]
		}
		return "detached@" + head
	}
	if s.Unborn {
		return s.Branch + " (new)"
	}
	return s.Branch
}

func Changes(s gitexec.Status) string {
	if s.Error != "" {
		return "-"
	}
	return fmt.Sprintf("S:%d M:%d ?:%d !:%d", s.Staged, s.Modified, s.Untracked, s.Conflicts)
}

func Sync(s gitexec.Status) string {
	if s.Error != "" || s.Upstream == "" {
		return "-"
	}
	if s.UpstreamGone {
		return "gone"
	}
	return fmt.Sprintf("+%d/-%d", s.Ahead, s.Behind)
}
