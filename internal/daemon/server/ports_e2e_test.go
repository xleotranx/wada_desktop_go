package server_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/daemon/orchestrator"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/server"
	"wada-desktop-go/internal/daemon/worktree"
	"wada-desktop-go/internal/protocol"
)

func TestTunneledPortPreviewHTTPAndTCPForward(t *testing.T) {
	ctx := t.Context()
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Dev-Path", r.URL.Path)
		_, _ = io.WriteString(w, "hello from tunneled "+r.URL.Path)
	}))
	defer devSrv.Close()
	u, err := url.Parse(devSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	devPort, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	rt, err := pig.New(ctx, pig.Options{Root: dataDir + "/pig"})
	if err != nil {
		t.Fatal(err)
	}
	wt := worktree.New(dataDir + "/wt")
	orch, err := orchestrator.New(ctx, orchestrator.Options{DataDir: dataDir, PiG: rt, Worktrees: wt})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(ctx, server.Config{
		DataDir: dataDir,
		Listen:  "127.0.0.1:0",
		Backend: orch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	cli, err := client.DialLocal(ctx, dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	fwd, err := cli.OpenPort(ctx, protocol.PortOpenRequest{Port: devPort, Name: "dev"})
	if err != nil {
		t.Fatalf("OpenPort: %v", err)
	}

	// 1. Test ProxyHTTP RPC (used by Web/PWA over E2EE tunnel).
	hresp, err := cli.ProxyHTTP(ctx, protocol.PortHTTPProxyRequest{
		ID:     fwd.ID,
		Method: "GET",
		Path:   "/api/ping",
	})
	if err != nil {
		t.Fatalf("ProxyHTTP: %v", err)
	}
	if hresp.Status != http.StatusOK || string(hresp.Body) != "hello from tunneled /api/ping" {
		t.Fatalf("ProxyHTTP got status=%d body=%q", hresp.Status, hresp.Body)
	}

	// 2. Test StartLocalForward binary TCP stream multiplexing.
	localAddr, stopFwd, err := cli.StartLocalForward(ctx, fwd.ID, 0)
	if err != nil {
		t.Fatalf("StartLocalForward: %v", err)
	}
	defer stopFwd()

	hc := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	resp, err := hc.Get("http://" + localAddr + "/live/hmr")
	if err != nil {
		t.Fatalf("GET local forward: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "hello from tunneled /live/hmr") {
		t.Fatalf("forwarded GET status=%d body=%q", resp.StatusCode, body)
	}

	if _, err := cli.ClosePort(ctx, protocol.PortCloseRequest{ID: fwd.ID}); err != nil {
		t.Fatalf("ClosePort: %v", err)
	}
}
