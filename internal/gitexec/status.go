package gitexec

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

type Status struct {
	Path         string `json:"path"`
	Name         string `json:"name"`
	Branch       string `json:"branch"`
	Head         string `json:"head"`
	Upstream     string `json:"upstream"`
	UpstreamGone bool   `json:"upstream_gone"`
	Detached     bool   `json:"detached"`
	Unborn       bool   `json:"unborn"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	Staged       int    `json:"staged"`
	Modified     int    `json:"modified"`
	Untracked    int    `json:"untracked"`
	Conflicts    int    `json:"conflicts"`
	Stash        int    `json:"stash"`
	Error        string `json:"error,omitempty"`
}

func Inspect(ctx context.Context, path string) (Status, error) {
	root, err := Root(ctx, path)
	if err != nil {
		return Status{}, err
	}
	s := Status{Path: root, Name: filepath.Base(root)}
	out, err := run(ctx, root, "status", "--porcelain=v2", "--branch", "--show-stash", "--untracked-files=all", "-z")
	if err != nil {
		return s, err
	}
	if err := parseStatus(out, &s); err != nil {
		return s, err
	}
	return s, nil
}

func parseStatus(out []byte, s *Status) error {
	trackingKnown := false
	records := bytes.Split(out, []byte{0})
	for i := 0; i < len(records); i++ {
		record := string(records[i])
		if record == "" {
			continue
		}
		switch record[0] {
		case '#':
			key, value, ok := strings.Cut(strings.TrimPrefix(record, "# "), " ")
			if !ok {
				return fmt.Errorf("invalid git status header %q", record)
			}
			switch key {
			case "branch.oid":
				if value == "(initial)" {
					s.Unborn = true
				} else {
					s.Head = value
				}
			case "branch.head":
				s.Branch = value
				s.Detached = value == "(detached)"
			case "branch.upstream":
				s.Upstream = value
			case "branch.ab":
				trackingKnown = true
				if _, err := fmt.Sscanf(value, "+%d -%d", &s.Ahead, &s.Behind); err != nil {
					return fmt.Errorf("invalid git tracking counts: %w", err)
				}
			case "stash":
				count, err := strconv.Atoi(value)
				if err != nil || count < 0 {
					return fmt.Errorf("invalid git stash count %q", value)
				}
				s.Stash = count
			}
		case '1', '2':
			parts := strings.SplitN(record, " ", 3)
			if len(parts) != 3 || len(parts[1]) != 2 {
				return fmt.Errorf("invalid git status record %q", record)
			}
			xy := parts[1]
			if xy[0] != '.' {
				s.Staged++
			}
			if xy[1] != '.' {
				s.Modified++
			}
			if record[0] == '2' {
				i++
				if i >= len(records) || len(records[i]) == 0 {
					return fmt.Errorf("git rename record is missing its source path")
				}
			}
		case 'u':
			s.Conflicts++
		case '?':
			s.Untracked++
		case '!':
		default:
			return fmt.Errorf("unrecognized git status record %q", record)
		}
	}
	s.UpstreamGone = s.Upstream != "" && !trackingKnown
	return nil
}
