package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"text/tabwriter"

	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
	"github.com/jemtod/GIT-Workspace-Manager/internal/present"
	"github.com/jemtod/GIT-Workspace-Manager/internal/workspace"
)

func (a *application) worktree(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(a.out, "Usage: gwm worktree list REPO [--json]\n       gwm worktree add REPO PATH BRANCH [--new] [--register]\n       gwm worktree remove REPO PATH")
		return flag.ErrHelp
	}
	command, args := args[0], args[1:]
	fs := flags("worktree " + command)
	jsonOutput := fs.Bool("json", false, "Write worktree list as JSON (list only)")
	newBranch := fs.Bool("new", false, "Create a new branch (add only)")
	register := fs.Bool("register", false, "Register the new worktree in the workspace (add only)")
	if command != "list" && command != "add" && command != "remove" {
		return fmt.Errorf("unknown worktree command %q", command)
	}
	usage := "gwm worktree list REPO [--json]"
	want := 1
	if command == "add" {
		want, usage = 3, "gwm worktree add REPO PATH BRANCH [--new] [--register]"
	} else if command == "remove" {
		want, usage = 2, "gwm worktree remove REPO PATH"
	}
	if err := a.parse(fs, args, usage); err != nil {
		return err
	}
	if fs.NArg() != want {
		return fmt.Errorf("usage: %s", usage)
	}
	if (*jsonOutput && command != "list") || ((*newBranch || *register) && command != "add") {
		return errors.New("--json is only available for list; --new and --register are only available for add")
	}
	repo, err := a.resolve(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	if err := a.requireRoot(opCtx, repo); err != nil {
		return err
	}
	switch command {
	case "list":
		worktrees, err := gitexec.Worktrees(opCtx, repo)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return writeJSON(a.out, worktrees)
		}
		w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "PATH\tBRANCH\tHEAD\tSTATE")
		for _, wt := range worktrees {
			branch, state := wt.Branch, "ready"
			if wt.Detached {
				branch = "(detached)"
			}
			if wt.Bare {
				state = "bare"
			}
			if wt.Locked {
				state = "locked"
			}
			if wt.Prunable {
				state = "prunable"
			}
			head := wt.Head
			if len(head) > 8 {
				head = head[:8]
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", present.Safe(wt.Path), present.Safe(branch), present.Safe(head), state)
		}
		return w.Flush()
	case "add":
		destination, err := filepath.Abs(fs.Arg(1))
		if err != nil {
			return err
		}
		if err := gitexec.AddWorktree(opCtx, repo, destination, fs.Arg(2), *newBranch); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "Created worktree:", present.Safe(destination))
		if *register {
			root, err := gitexec.Root(opCtx, destination)
			if err != nil {
				return fmt.Errorf("worktree was created but registration failed: %w", err)
			}
			if err := workspace.Update(ctx, a.config, func(cfg *workspace.Config) error {
				cfg.Repositories = append(cfg.Repositories, root)
				return nil
			}); err != nil {
				return fmt.Errorf("worktree was created but registration failed; run gwm add %q: %w", destination, err)
			}
		}
		return nil
	default:
		path, err := workspace.CanonicalPath(fs.Arg(1))
		if err != nil {
			return err
		}
		cfg, err := a.load()
		if err != nil {
			return err
		}
		if err := gitexec.RemoveWorktree(opCtx, repo, path); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "Removed worktree:", present.Safe(path))
		for _, registered := range cfg.Repositories {
			if registered != path {
				continue
			}
			return workspace.Update(ctx, a.config, func(cfg *workspace.Config) error {
				remaining := make([]string, 0, len(cfg.Repositories))
				for _, p := range cfg.Repositories {
					if p != path {
						remaining = append(remaining, p)
					}
				}
				cfg.Repositories = remaining
				return nil
			})
		}
		return nil
	}
}
