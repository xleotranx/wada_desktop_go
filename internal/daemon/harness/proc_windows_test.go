//go:build windows

package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wada-desktop-go/internal/protocol"
)

func TestPiStartsFromCmdShimOnPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Pi Install")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The shim forwards stdin/stdout to the RPC fixture like the Pi installer.
	const shim = "@echo off\r\nif not \"%~1\"==\"--skill\" exit /b 1\r\n" +
		"if not \"%~2\"==\"R&D\\SKILL.md\" exit /b 2\r\n" +
		"shift\r\nshift\r\nif not \"%~1\"==\"--mode\" exit /b 3\r\n" +
		"if not exist \"%~9\" exit /b 4\r\n" +
		"\"%WADA_TEST_PI_EXE%\" \"-test.run=^TestHelperProcess$\"\r\n"
	if err := os.WriteFile(filepath.Join(dir, "pi.cmd"), []byte(shim), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	t.Setenv("TMP", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sess, err := (piProvider{}).Start(ctx, SessionOptions{
		SessionID: "s_pi", Directory: t.TempDir(),
		Args: []string{"--skill", `R&D\SKILL.md`},
		Env:  []string{"WADA_TEST_HARNESS=pi", "WADA_TEST_PI_EXE=" + exe},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if err := sess.Send(ctx, "continue"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, sess, protocol.EventTurnSucceeded)
}
