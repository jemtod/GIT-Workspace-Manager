package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/jemtod/GIT-Workspace-Manager/internal/dashboard"
	"github.com/jemtod/GIT-Workspace-Manager/internal/gitexec"
	"github.com/jemtod/GIT-Workspace-Manager/internal/present"
	"github.com/jemtod/GIT-Workspace-Manager/internal/workspace"
)

const help = `Git Workspace Manager

Usage: gwm [--config FILE] [--timeout 15s] [--jobs 8] COMMAND

Commands:
  add PATH... [--recursive] [--depth 4]   Register repositories
  remove REPO...                         Unregister; keep files on disk
  scan [PATH] [--depth 4] [--json]         Discover repositories without saving
  list [--json]                          List registered paths
  status [REPO...] [--dirty] [--json]     Show branch and working tree status
  dashboard                              Open the keyboard dashboard
  fetch REPO | fetch --all [--json]       Fetch without merging or checking out
  worktree list REPO [--json]             List worktrees
  worktree add REPO PATH BRANCH [--new]   Add a worktree; --new creates a branch
  worktree remove REPO PATH               Remove a clean, unlocked worktree
  version                                Print version

No command: dashboard in a terminal, otherwise a plain status table.
REPO accepts a path or a unique registered folder name.
Global options go before COMMAND. Command options may go after paths.
Use -- before a path that starts with a dash.

Examples:
  gwm add ~/Projects --recursive
  gwm status --dirty
  gwm status --filter backend --sort state
  gwm fetch --all
  gwm worktree add ~/Projects/api ~/Projects/api-fix fix/login --new

Status uses local Git data. Ahead/behind reflects the last fetched tracking refs.
S = staged, M = modified, ? = untracked, ! = conflicted paths.
Run gwm COMMAND --help for command options.
`

type application struct {
	config  string
	timeout time.Duration
	jobs    int
	in      *os.File
	out     io.Writer
	errOut  io.Writer
	version string
}

func Run(ctx context.Context, args []string, in *os.File, out, errOut io.Writer, version string) int {
	a := &application{timeout: 15 * time.Second, jobs: 8, in: in, out: out, errOut: errOut, version: version}
	fs := flags("gwm")
	fs.StringVar(&a.config, "config", "", "Registry file (default: user config directory; GWM_CONFIG overrides)")
	fs.DurationVar(&a.timeout, "timeout", a.timeout, "Timeout for each Git operation")
	fs.IntVar(&a.jobs, "jobs", a.jobs, "Maximum parallel repository operations")
	showVersion := fs.Bool("version", false, "Print version")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(out, help)
			return 0
		}
		fmt.Fprintln(errOut, "Error:", present.Safe(err.Error()))
		return 2
	}
	if *showVersion {
		fmt.Fprintln(out, "gwm", version)
		return 0
	}
	if a.jobs < 1 || a.jobs > 64 || a.timeout <= 0 {
		fmt.Fprintln(errOut, "Error: --jobs must be 1..64 and --timeout must be positive")
		return 2
	}
	var err error
	if a.config == "" {
		a.config, err = workspace.DefaultPath()
		if err != nil {
			fmt.Fprintln(errOut, "Error:", present.Safe(err.Error()))
			return 1
		}
	}
	args = fs.Args()
	command := "status"
	if len(args) == 0 {
		if terminal(in, out) {
			command = "dashboard"
		}
	} else {
		command, args = args[0], args[1:]
	}
	if command == "help" {
		fmt.Fprint(out, help)
		return 0
	}
	if command == "version" {
		fmt.Fprintln(out, "gwm", version)
		return 0
	}
	switch command {
	case "add":
		err = a.add(ctx, args)
	case "remove":
		err = a.remove(ctx, args)
	case "scan":
		err = a.scan(ctx, args)
	case "list":
		err = a.list(args)
	case "status":
		err = a.status(ctx, args)
	case "dashboard":
		err = a.dashboard(ctx, args)
	case "fetch":
		err = a.fetch(ctx, args)
	case "worktree":
		err = a.worktree(ctx, args)
	default:
		err = fmt.Errorf("unknown command %q; run gwm --help", command)
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(errOut, "Error:", present.Safe(err.Error()))
		return 1
	}
	return 0
}

func terminal(in *os.File, out io.Writer) bool {
	f, ok := out.(*os.File)
	return in != nil && ok && term.IsTerminal(in.Fd()) && term.IsTerminal(f.Fd()) && os.Getenv("TERM") != "dumb"
}

func flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func (a *application) parse(fs *flag.FlagSet, args []string, usage string) error {
	var opts, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "h" || name == "help" {
			fmt.Fprintln(a.out, "Usage:", usage)
			fs.SetOutput(a.out)
			fs.PrintDefaults()
			return flag.ErrHelp
		}
		f := fs.Lookup(name)
		if f == nil {
			return fmt.Errorf("unknown option %q; usage: %s", arg, usage)
		}
		opts = append(opts, arg)
		boolean, ok := f.Value.(interface{ IsBoolFlag() bool })
		if !hasValue && (!ok || !boolean.IsBoolFlag()) {
			if i+1 >= len(args) {
				return fmt.Errorf("option %s requires a value", arg)
			}
			i++
			opts = append(opts, args[i])
		}
	}
	opts = append(opts, "--")
	opts = append(opts, positional...)
	return fs.Parse(opts)
}

func (a *application) load() (workspace.Config, error) { return workspace.Load(a.config) }

func (a *application) root(ctx context.Context, path string) (string, error) {
	opCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	return gitexec.Root(opCtx, path)
}

func (a *application) requireRoot(ctx context.Context, path string) error {
	root, err := a.root(ctx, path)
	if err != nil {
		return err
	}
	if filepath.Clean(root) != filepath.Clean(path) {
		return fmt.Errorf("registered path %q is no longer a repository root (Git resolved %q); unregister it and add the correct root", path, root)
	}
	return nil
}

func (a *application) fetchRepository(ctx context.Context, path string) error {
	opCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	if err := a.requireRoot(opCtx, path); err != nil {
		return err
	}
	return gitexec.Fetch(opCtx, path)
}

func (a *application) discover(ctx context.Context, path string, depth int) ([]string, error) {
	opCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	return gitexec.Discover(opCtx, path, depth)
}

func (a *application) add(ctx context.Context, args []string) error {
	fs := flags("add")
	recursive := fs.Bool("recursive", false, "Discover repositories under each path")
	depth := fs.Int("depth", 4, "Discovery depth; root is depth 0")
	if err := a.parse(fs, args, "gwm add PATH... [--recursive] [--depth 4]"); err != nil {
		return err
	}
	if fs.NArg() == 0 || *depth < 0 {
		return errors.New("provide at least one path and a nonnegative --depth")
	}
	var paths []string
	var failures []error
	for _, path := range fs.Args() {
		var found []string
		var err error
		if *recursive {
			found, err = a.discover(ctx, path, *depth)
		} else {
			var root string
			root, err = a.root(ctx, path)
			if err == nil {
				found = []string{root}
			}
		}
		paths = append(paths, found...)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
		}
	}
	if len(paths) > 0 {
		added := 0
		err := workspace.Update(ctx, a.config, func(cfg *workspace.Config) error {
			seen := make(map[string]bool, len(cfg.Repositories))
			for _, path := range cfg.Repositories {
				seen[path] = true
			}
			for _, path := range paths {
				if !seen[path] {
					cfg.Repositories = append(cfg.Repositories, path)
					seen[path] = true
					added++
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Registered %d new repositories.\nConfig: %s\n", added, present.Safe(a.config))
	} else if len(failures) == 0 {
		fmt.Fprintln(a.out, "No repositories found. Try a deeper --depth or another path.")
	}
	return errors.Join(failures...)
}

func (a *application) resolve(ctx context.Context, selector string) (string, error) {
	abs, err := filepath.Abs(selector)
	if err != nil {
		return "", err
	}
	if canonical, canonicalErr := workspace.CanonicalPath(abs); canonicalErr == nil {
		abs = canonical
	}
	cfg, err := a.load()
	if err != nil {
		return "", err
	}
	var matches []string
	for _, path := range cfg.Repositories {
		if filepath.Clean(path) == filepath.Clean(abs) {
			return path, nil
		}
		if filepath.Base(path) == selector && selector != "." && selector != ".." {
			matches = append(matches, path)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("repository name %q is ambiguous; use its full path", selector)
	}
	if info, statErr := os.Stat(abs); statErr == nil && info.IsDir() {
		return a.root(ctx, abs)
	}
	return "", fmt.Errorf("repository %q not found; use a repository path or run gwm list", selector)
}

func (a *application) remove(ctx context.Context, args []string) error {
	fs := flags("remove")
	if err := a.parse(fs, args, "gwm remove REPO..."); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("provide at least one repository to unregister")
	}
	paths := make(map[string]bool)
	for _, selector := range fs.Args() {
		path, err := a.resolve(ctx, selector)
		if err != nil {
			return err
		}
		paths[path] = true
	}
	cfg, err := a.load()
	if err != nil {
		return err
	}
	registered := make(map[string]bool, len(cfg.Repositories))
	for _, path := range cfg.Repositories {
		registered[path] = true
	}
	for path := range paths {
		if !registered[path] {
			return fmt.Errorf("repository %q is not registered", path)
		}
	}
	removed := 0
	err = workspace.Update(ctx, a.config, func(cfg *workspace.Config) error {
		registered := make(map[string]bool, len(cfg.Repositories))
		for _, path := range cfg.Repositories {
			registered[path] = true
		}
		for path := range paths {
			if !registered[path] {
				return fmt.Errorf("repository %q is not registered", path)
			}
		}
		remaining := make([]string, 0, len(cfg.Repositories))
		for _, path := range cfg.Repositories {
			if paths[path] {
				removed++
			} else {
				remaining = append(remaining, path)
			}
		}
		cfg.Repositories = remaining
		return nil
	})
	if err == nil {
		fmt.Fprintf(a.out, "Unregistered %d repositories. Files were kept on disk.\n", removed)
	}
	return err
}

func (a *application) scan(ctx context.Context, args []string) error {
	fs := flags("scan")
	depth := fs.Int("depth", 4, "Discovery depth; root is depth 0")
	jsonOutput := fs.Bool("json", false, "Write a JSON array of repository paths")
	if err := a.parse(fs, args, "gwm scan [PATH] [--depth 4] [--json]"); err != nil {
		return err
	}
	if fs.NArg() > 1 || *depth < 0 {
		return errors.New("scan accepts one path and a nonnegative --depth")
	}
	root := "."
	if fs.NArg() == 1 {
		root = fs.Arg(0)
	}
	paths, scanErr := a.discover(ctx, root, *depth)
	if paths == nil {
		paths = []string{}
	}
	if *jsonOutput {
		if err := writeJSON(a.out, paths); err != nil {
			return err
		}
	} else {
		for _, path := range paths {
			fmt.Fprintln(a.out, present.Safe(path))
		}
		if len(paths) == 0 {
			fmt.Fprintln(a.out, "No repositories found.")
		}
	}
	return scanErr
}

func (a *application) list(args []string) error {
	fs := flags("list")
	jsonOutput := fs.Bool("json", false, "Write a JSON array of registered paths")
	if err := a.parse(fs, args, "gwm list [--json]"); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("list does not accept repository arguments")
	}
	cfg, err := a.load()
	if err != nil {
		return err
	}
	if *jsonOutput {
		return writeJSON(a.out, cfg.Repositories)
	}
	for _, path := range cfg.Repositories {
		fmt.Fprintln(a.out, present.Safe(path))
	}
	if len(cfg.Repositories) == 0 {
		fmt.Fprintln(a.out, "No registered repositories. Run: gwm add ~/Projects --recursive")
	}
	return nil
}

func (a *application) inspect(ctx context.Context, paths []string) []gitexec.Status {
	results := make([]gitexec.Status, len(paths))
	a.parallel(ctx, len(paths), func(i int) {
		opCtx, cancel := context.WithTimeout(ctx, a.timeout)
		defer cancel()
		s, err := gitexec.Inspect(opCtx, paths[i])
		if err == nil && filepath.Clean(s.Path) != filepath.Clean(paths[i]) {
			err = fmt.Errorf("registered path is no longer a repository root (Git resolved %q); unregister it and add the correct root", s.Path)
		}
		if err != nil {
			s = gitexec.Status{Path: paths[i], Name: filepath.Base(paths[i]), Error: err.Error()}
		}
		results[i] = s
	})
	return results
}

func (a *application) parallel(ctx context.Context, count int, fn func(int)) {
	var wg sync.WaitGroup
	queue := make(chan int)
	for range min(a.jobs, count) {
		wg.Go(func() {
			for index := range queue {
				fn(index)
			}
		})
	}
	for index := range count {
		queue <- index
	}
	close(queue)
	wg.Wait()
}

func (a *application) status(ctx context.Context, args []string) error {
	fs := flags("status")
	jsonOutput := fs.Bool("json", false, "Write a JSON array including per-repository errors")
	dirty := fs.Bool("dirty", false, "Only show changed or unavailable repositories")
	filter := fs.String("filter", "", "Case-insensitive search by name, branch, or path")
	sortBy := fs.String("sort", "name", "Sort by name, path, or state")
	if err := a.parse(fs, args, "gwm status [REPO...] [--dirty] [--filter TEXT] [--sort name|path|state] [--json]"); err != nil {
		return err
	}
	if *sortBy != "name" && *sortBy != "path" && *sortBy != "state" {
		return errors.New("--sort must be name, path, or state")
	}
	var paths []string
	if fs.NArg() == 0 {
		cfg, err := a.load()
		if err != nil {
			return err
		}
		paths = cfg.Repositories
	} else {
		seen := make(map[string]bool)
		for _, selector := range fs.Args() {
			path, err := a.resolve(ctx, selector)
			if err != nil {
				return err
			}
			if !seen[path] {
				paths = append(paths, path)
				seen[path] = true
			}
		}
	}
	all := a.inspect(ctx, paths)
	statuses := make([]gitexec.Status, 0, len(all))
	failed := 0
	for _, s := range all {
		if s.Error != "" {
			failed++
		}
		if *dirty && !present.Dirty(s) && s.Error == "" {
			continue
		}
		needle := strings.ToLower(*filter)
		if needle != "" && !strings.Contains(strings.ToLower(s.Name+"\n"+s.Path+"\n"+s.Branch), needle) {
			continue
		}
		statuses = append(statuses, s)
	}
	sort.SliceStable(statuses, func(i, j int) bool {
		left, right := statuses[i], statuses[j]
		var x, y string
		switch *sortBy {
		case "path":
			x, y = left.Path, right.Path
		case "state":
			x, y = present.State(left), present.State(right)
		default:
			x, y = strings.ToLower(left.Name), strings.ToLower(right.Name)
		}
		if x == y {
			return left.Path < right.Path
		}
		return x < y
	})
	if *jsonOutput {
		if err := writeJSON(a.out, statuses); err != nil {
			return err
		}
	} else if len(statuses) == 0 {
		if len(paths) == 0 {
			fmt.Fprintln(a.out, "No registered repositories. Run: gwm add ~/Projects --recursive")
		} else {
			fmt.Fprintln(a.out, "No repositories match these filters.")
		}
	} else {
		w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "REPOSITORY\tBRANCH\tSTATE\tAHEAD/BEHIND\tCHANGES\tSTASH\tPATH")
		for _, s := range statuses {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", present.Safe(s.Name), present.Safe(present.Branch(s)), present.State(s), present.Sync(s), present.Changes(s), s.Stash, present.Safe(s.Path))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "\nS: staged  M: modified  ?: untracked  !: conflicts. Ahead/behind uses local tracking refs.")
		for _, s := range statuses {
			if s.Error != "" {
				fmt.Fprintf(a.errOut, "%s: %s\n", present.Safe(s.Path), present.Safe(s.Error))
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("could not inspect %d repositories", failed)
	}
	return ctx.Err()
}

func (a *application) dashboard(ctx context.Context, args []string) error {
	fs := flags("dashboard")
	if err := a.parse(fs, args, "gwm dashboard"); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("dashboard does not accept arguments; use gwm add to register repositories")
	}
	if !terminal(a.in, a.out) {
		return errors.New("dashboard needs an interactive terminal; use gwm status or gwm status --json")
	}
	return dashboard.Run(ctx, a.in, a.out, dashboard.Options{
		ConfigPath: a.config,
		Version:    a.version,
		Load: func(ctx context.Context) ([]gitexec.Status, error) {
			cfg, err := a.load()
			if err != nil {
				return nil, err
			}
			statuses := a.inspect(ctx, cfg.Repositories)
			return statuses, ctx.Err()
		},
		Fetch: func(ctx context.Context, path string) error {
			return a.fetchRepository(ctx, path)
		},
	})
}

func (a *application) fetch(ctx context.Context, args []string) error {
	fs := flags("fetch")
	all := fs.Bool("all", false, "Fetch every registered repository")
	jsonOutput := fs.Bool("json", false, "Write per-repository fetch results as JSON")
	if err := a.parse(fs, args, "gwm fetch REPO | gwm fetch --all [--json]"); err != nil {
		return err
	}
	var paths []string
	if *all && fs.NArg() == 0 {
		cfg, err := a.load()
		if err != nil {
			return err
		}
		paths = cfg.Repositories
	} else if !*all && fs.NArg() == 1 {
		path, err := a.resolve(ctx, fs.Arg(0))
		if err != nil {
			return err
		}
		paths = []string{path}
	} else {
		return errors.New("choose one repository or --all")
	}
	type result struct {
		Path  string `json:"path"`
		Error string `json:"error,omitempty"`
	}
	results := make([]result, len(paths))
	a.parallel(ctx, len(paths), func(i int) {
		results[i].Path = paths[i]
		if err := a.fetchRepository(ctx, paths[i]); err != nil {
			results[i].Error = err.Error()
		}
	})
	failed := 0
	for _, r := range results {
		if r.Error != "" {
			failed++
		}
		if !*jsonOutput {
			if r.Error == "" {
				fmt.Fprintln(a.out, "Fetched:", present.Safe(r.Path))
			} else {
				fmt.Fprintf(a.errOut, "%s: %s\n", present.Safe(r.Path), present.Safe(r.Error))
			}
		}
	}
	if *jsonOutput {
		if err := writeJSON(a.out, results); err != nil {
			return err
		}
	} else if len(paths) == 0 {
		fmt.Fprintln(a.out, "No registered repositories. Run: gwm add ~/Projects --recursive")
	}
	if failed > 0 {
		return fmt.Errorf("fetch failed for %d repositories", failed)
	}
	return ctx.Err()
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
