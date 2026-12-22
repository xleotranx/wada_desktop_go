package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/protocol"
)

func runConfigCmd(ctx context.Context, c *client.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: wada config get|set|clear [flags]")
	}
	switch args[0] {
	case "get":
		fs := flag.NewFlagSet("config get", flag.ContinueOnError)
		project := fs.String("project", "", "Project ID")
		workspace := fs.String("workspace", "", "Workspace ID")
		session := fs.String("session", "", "Session ID")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		eff, err := c.EffectiveConfig(ctx, protocol.ConfigScopeRequest{
			Project: *project, Workspace: *workspace, Session: *session,
		})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(eff)

	case "set":
		fs := flag.NewFlagSet("config set", flag.ContinueOnError)
		scope := fs.String("scope", "global", "global|project|workspace|session")
		id := fs.String("id", "", "Scope ID (omitted for global)")
		key := fs.String("key", "", "Config key")
		mode := fs.String("mode", "override", "override|append|disable")
		value := fs.String("value", "null", "JSON value")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *key == "" {
			return fmt.Errorf("--key is required")
		}
		raw := json.RawMessage(*value)
		if !json.Valid(raw) {
			return fmt.Errorf("--value must be valid JSON")
		}
		return c.SetScopedConfig(ctx, protocol.ConfigSetRequest{
			ScopeKind: *scope, ScopeID: *id, Key: *key, Mode: *mode, Value: raw,
		})

	case "clear":
		fs := flag.NewFlagSet("config clear", flag.ContinueOnError)
		scope := fs.String("scope", "global", "global|project|workspace|session")
		id := fs.String("id", "", "Scope ID (omitted for global)")
		key := fs.String("key", "", "Config key")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *key == "" {
			return fmt.Errorf("--key is required")
		}
		return c.ClearScopedConfig(ctx, protocol.ConfigClearRequest{
			ScopeKind: *scope, ScopeID: *id, Key: *key,
		})

	default:
		return fmt.Errorf("unknown config subcommand %q (expected get, set, or clear)", args[0])
	}
}

func runPortsCmd(ctx context.Context, c *client.Client, args []string) error {
	if len(args) == 0 || args[0] == "ls" {
		list, err := c.ListPorts(ctx)
		if err != nil {
			return err
		}
		for _, f := range list {
			fmt.Printf("%s\t:%d\t%s\t%s\n", f.ID, f.Port, f.Name, f.Service)
		}
		return nil
	}
	switch args[0] {
	case "open":
		if len(args) < 2 {
			return fmt.Errorf("usage: wada ports open <port> [name]")
		}
		port, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("invalid port %q", args[1])
		}
		name := ""
		if len(args) >= 3 {
			name = args[2]
		}
		f, err := c.OpenPort(ctx, protocol.PortOpenRequest{Port: port, Name: name})
		if err != nil {
			return err
		}
		fmt.Printf("%s\t:%d\t%s\n", f.ID, f.Port, f.Name)
		return nil

	case "close":
		if len(args) < 2 {
			return fmt.Errorf("usage: wada ports close <id-or-port>")
		}
		req := protocol.PortCloseRequest{ID: args[1]}
		if p, err := strconv.Atoi(args[1]); err == nil {
			req = protocol.PortCloseRequest{Port: p}
		}
		_, err := c.ClosePort(ctx, req)
		return err

	case "forward":
		fs := flag.NewFlagSet("ports forward", flag.ContinueOnError)
		localPort := fs.Int("local-port", 0, "Local loopback port (0 = auto)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: wada ports forward [--local-port N] <forward-id>")
		}
		addr, stop, err := c.StartLocalForward(ctx, fs.Arg(0), *localPort)
		if err != nil {
			return err
		}
		defer stop()
		fmt.Printf("forwarding http://%s -> %s (Ctrl+C to stop)\n", addr, fs.Arg(0))
		sctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer cancel()
		<-sctx.Done()
		return nil

	default:
		return fmt.Errorf("unknown ports subcommand %q (expected ls, open, close, or forward)", args[0])
	}
}
