package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/protocol"
)

func runProjectCmd(ctx context.Context, c *client.Client, remote bool, args []string) error {
	const use = "usage: wada project <ls [--archived] | add [DIR] | rename <id> <name> | rm <id>>"
	if len(args) == 0 {
		return errors.New(use)
	}
	switch args[0] {
	case "ls":
		fs := flag.NewFlagSet("project ls", flag.ContinueOnError)
		archived := fs.Bool("archived", false, "Include archived projects")
		if err := parseFlags(fs, args[1:]); err != nil {
			return err
		}
		list, err := c.Projects(ctx, *archived)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, p := range list {
			state := ""
			if p.Archived != 0 {
				state = "archived"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Root, state)
		}
		return tw.Flush()
	case "add":
		dir := "."
		if len(args) > 1 {
			dir = args[1]
		}
		root, err := workDir(remote, dir)
		if err != nil {
			return err
		}
		if root == "" {
			return errors.New("usage: wada project add DIR (a remote daemon needs the folder on its machine)")
		}
		added, err := c.AddProject(ctx, root)
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\t%s\n", added.Project.ID, added.Project.Name, added.Workspace.ID)
		return nil
	case "rename":
		if len(args) < 3 {
			return errors.New("usage: wada project rename <id> <name> (an empty name goes back to the folder's)")
		}
		return c.RenameProject(ctx, args[1], strings.Join(args[2:], " "))
	case "rm":
		if len(args) < 2 {
			return errors.New("usage: wada project rm <id>")
		}
		return c.ArchiveProject(ctx, args[1])
	}
	return errors.New(use)
}

func runWorkspaceCmd(ctx context.Context, c *client.Client, remote bool, args []string) error {
	const use = "usage: wada workspace <ls | create | rename <id> <title> | archive <id> [--force] | restore <id> |\n" +
		"  config <id> | trust <id> | setup <id> | start <id> <service> | stop <id> <service> |\n" +
		"  commit <id> [-m MSG] | pr <id> [--title T] [--body B] [--draft]>"
	if len(args) == 0 {
		return errors.New(use)
	}
	switch args[0] {
	case "ls":
		fs := flag.NewFlagSet("workspace ls", flag.ContinueOnError)
		project := fs.String("project", "", "Only this project's")
		archived := fs.Bool("archived", false, "Include archived workspaces")
		if err := parseFlags(fs, args[1:]); err != nil {
			return err
		}
		list, err := c.Workspaces(ctx, protocol.WorkspacesListRequest{Project: *project, Archived: *archived})
		if err != nil {
			return err
		}
		return printWorkspacesTo(os.Stdout, list)
	case "create":
		req, err := parseCreate(ctx, c, remote, "workspace create", args[1:])
		if err != nil {
			return err
		}
		w, err := c.CreateWorkspace(ctx, req)
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\t%s\n", w.ID, w.Branch, w.Directory)
		return nil
	case "rename":
		if len(args) < 3 {
			return errors.New("usage: wada workspace rename <id> <title>")
		}
		return c.RenameWorkspace(ctx, args[1], strings.Join(args[2:], " "))
	case "archive":
		fs := flag.NewFlagSet("workspace archive", flag.ContinueOnError)
		force := fs.Bool("force", false, "Discard uncommitted changes; commits stay on the branch")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New("usage: wada workspace archive <id> [--force]")
		}
		err = c.ArchiveWorkspace(ctx, pos[0], *force)
		var rerr *protocol.RPCError
		if errors.As(err, &rerr) && rerr.Code == protocol.ErrCodeConflict {
			return fmt.Errorf("%s; --force discards it", rerr.Message)
		}
		return err
	case "restore":
		if len(args) < 2 {
			return errors.New("usage: wada workspace restore <id>")
		}
		w, err := c.RestoreWorkspace(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\t%s\n", w.ID, w.Branch, w.Directory)
		return nil
	case "config":
		if len(args) != 2 {
			return errors.New("usage: wada workspace config <id>")
		}
		cfg, err := c.WorkspaceConfig(ctx, args[1])
		if err != nil {
			return err
		}
		printConfig(cfg)
		return nil
	case "trust":
		if len(args) != 2 {
			return errors.New("usage: wada workspace trust <id>")
		}
		cfg, err := c.WorkspaceConfig(ctx, args[1])
		if err != nil {
			return err
		}
		if !cfg.Found {
			return errors.New("the workspace has no wada.json")
		}
		// Trust is bound to the hash read here, so what is printed is what
		// was trusted.
		if err := c.TrustWorkspaceConfig(ctx, args[1], cfg.Hash); err != nil {
			return err
		}
		cfg.Trusted = true
		printConfig(cfg)
		return nil
	case "setup":
		if len(args) != 2 {
			return errors.New("usage: wada workspace setup <id>")
		}
		t, err := c.RunSetup(ctx, args[1])
		if err != nil {
			return untrustedHint(err, args[1])
		}
		fmt.Printf("%s\t%s\t(wada terminal attach %s)\n", t.ID, t.Command, t.ID)
		return nil
	case "start":
		if len(args) != 3 {
			return errors.New("usage: wada workspace start <id> <service>")
		}
		t, err := c.StartService(ctx, args[1], args[2])
		if err != nil {
			return untrustedHint(err, args[1])
		}
		fmt.Printf("%s\t%s\t(wada terminal attach %s)\n", t.ID, t.Command, t.ID)
		return nil
	case "stop":
		if len(args) != 3 {
			return errors.New("usage: wada workspace stop <id> <service>")
		}
		return c.StopService(ctx, args[1], args[2])
	case "commit":
		fs := flag.NewFlagSet("workspace commit", flag.ContinueOnError)
		msg := fs.String("m", "", "The message (default: one the model writes)")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil || len(pos) != 1 {
			return errors.New("usage: wada workspace commit <id> [-m MSG]")
		}
		if *msg == "" {
			if *msg, err = c.DraftCommit(ctx, pos[0]); err != nil {
				return err
			}
		}
		sha, err := c.Commit(ctx, pos[0], *msg)
		if err != nil {
			return err
		}
		fmt.Printf("%s\n%s\n", sha, *msg)
		return nil
	case "pr":
		fs := flag.NewFlagSet("workspace pr", flag.ContinueOnError)
		title := fs.String("title", "", "The title (default: the model writes title and body)")
		body := fs.String("body", "", "The description")
		draft := fs.Bool("draft", false, "Open it as a draft")
		pos, err := parseInterspersed(fs, args[1:])
		if err != nil || len(pos) != 1 {
			return errors.New("usage: wada workspace pr <id> [--title T] [--body B] [--draft]")
		}
		if *title == "" {
			d, err := c.DraftPR(ctx, pos[0])
			if err != nil {
				return err
			}
			*title, *body = d.Title, cmpOr(*body, d.Body)
		}
		pr, err := c.CreateWorkspacePR(ctx, protocol.WorkspacePRRequest{Workspace: pos[0], Title: *title, Body: *body, Draft: *draft})
		if err != nil {
			return err
		}
		if pr != nil {
			fmt.Printf("#%d\t%s\t%s\n", pr.Number, pr.Title, pr.URL)
		}
		return nil
	}
	return errors.New(use)
}

// printConfig prints a wada.json: whether it is trusted, its setup and its
// services with their ports.
func printConfig(cfg protocol.WorkspaceConfig) {
	printConfigTo(os.Stdout, cfg)
}

// printConfigTo lists every command a wada.json runs, as trusting it allows
// them all.
func printConfigTo(out io.Writer, cfg protocol.WorkspaceConfig) {
	if !cfg.Found {
		fmt.Fprintln(out, "no wada.json")
		return
	}
	if cfg.Error != "" {
		fmt.Fprintln(out, cfg.Error)
		return
	}
	state := "not trusted"
	if cfg.Trusted {
		state = "trusted"
	}
	fmt.Fprintf(out, "wada.json (%s)\n", state)
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for _, cmd := range cfg.Setup {
		fmt.Fprintf(tw, "setup\t\t%s\t%s\n", cmd, runState(cfg.SetupTerminal))
	}
	for _, svc := range cfg.Services {
		fmt.Fprintf(tw, "%s\t:%d\t%s\t%s\n", svc.Name, svc.Port, svc.Command, runState(svc.Terminal))
	}
	for _, cmd := range cfg.Teardown {
		fmt.Fprintf(tw, "teardown\t\t%s\t\n", cmd)
	}
	_ = tw.Flush()
}

func runState(t *protocol.TerminalInfo) string {
	switch {
	case t == nil:
		return ""
	case t.Running:
		return "running " + t.ID
	}
	return fmt.Sprintf("exited %d %s", t.ExitCode, t.ID)
}

// untrustedHint says how to trust a wada.json the daemon refused to run.
func untrustedHint(err error, id string) error {
	var rerr *protocol.RPCError
	if errors.As(err, &rerr) && rerr.Code == protocol.ErrCodeConflict {
		return fmt.Errorf("%s; review it with `wada workspace config %s` and allow it with `wada workspace trust %s`", rerr.Message, id, id)
	}
	return err
}

// worktreeFlags are the flags that say how a new worktree starts.
type worktreeFlags struct {
	base, checkout, slug, title, existing *string
	pr                                    *int
}

func addWorktreeFlags(fs *flag.FlagSet) worktreeFlags {
	return worktreeFlags{
		base:     fs.String("base", "", "Branch off this ref (default: origin's default branch)"),
		checkout: fs.String("checkout", "", "Check out this branch instead of branching off"),
		pr:       fs.Int("pr", 0, "Check out this pull request"),
		existing: fs.String("existing", "", "Use this worktree already on disk"),
		slug:     fs.String("slug", "", "Name the worktree and its new branch"),
		title:    fs.String("title", "", "The workspace's title"),
	}
}

// request turns the flags into a creation in project.
func (f worktreeFlags) request(project string) (protocol.WorkspaceCreateRequest, error) {
	req := protocol.WorkspaceCreateRequest{IdempotencyKey: "cli_" + uuid.NewString(), Project: project,
		Isolation: protocol.IsolationWorktree, Mode: protocol.StartBranchOff, From: *f.base, Slug: *f.slug, Title: *f.title}
	set := 0
	for _, on := range []bool{*f.base != "", *f.checkout != "", *f.pr != 0, *f.existing != ""} {
		if on {
			set++
		}
	}
	if set > 1 {
		return req, errors.New("use one of --base, --checkout, --pr and --existing")
	}
	switch {
	case *f.checkout != "":
		req.Mode, req.From = protocol.StartCheckoutBranch, *f.checkout
	case *f.pr != 0:
		req.Mode, req.From, req.PR = protocol.StartCheckoutPR, "", *f.pr
	case *f.existing != "":
		req.Isolation, req.Mode, req.From, req.Path = protocol.IsolationExisting, "", "", *f.existing
	}
	return req, nil
}

// parseCreate reads `workspace create` flags; the project is --project, or
// the one at --dir (default the current folder), added when it is new.
func parseCreate(ctx context.Context, c *client.Client, remote bool, name string, args []string) (protocol.WorkspaceCreateRequest, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	project := fs.String("project", "", "The project's ID")
	dir := fs.String("dir", "", "The project's folder, when --project isn't given (default: the current one)")
	wt := addWorktreeFlags(fs)
	if err := parseFlags(fs, args); err != nil {
		return protocol.WorkspaceCreateRequest{}, err
	}
	id := *project
	if id == "" {
		var err error
		if id, err = projectAt(ctx, c, remote, *dir); err != nil {
			return protocol.WorkspaceCreateRequest{}, err
		}
	}
	if *wt.existing != "" && !remote {
		abs, err := workDir(false, *wt.existing)
		if err != nil {
			return protocol.WorkspaceCreateRequest{}, err
		}
		*wt.existing = abs
	}
	return wt.request(id)
}

// projectAt adds, or finds, the project at a folder.
func projectAt(ctx context.Context, c *client.Client, remote bool, dir string) (string, error) {
	root, err := workDir(remote, cmpOr(dir, "."))
	if err != nil {
		return "", err
	}
	if root == "" || root == "." && remote {
		return "", errors.New("a remote daemon needs --project or --dir with a folder on its machine")
	}
	added, err := c.AddProject(ctx, root)
	if err != nil {
		return "", err
	}
	return added.Project.ID, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// newWorktreeTimeout bounds making a worktree, which fetches first.
const newWorktreeTimeout = 2 * time.Minute

// printWorkspacesTo lists workspaces one to a line, with the user's title
// last since it may have spaces.
func printWorkspacesTo(out io.Writer, list []protocol.WorkspaceInfo) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for _, w := range list {
		state := string(w.Isolation)
		if w.Archived != 0 {
			state += ", archived"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", w.ID, w.Project, w.Branch, w.Directory, state, w.Title)
	}
	return tw.Flush()
}
