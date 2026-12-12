//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestTerminalResizeSequence(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	sizes := make(chan [2]int, 8)
	stop := watchResize(int(slave.Fd()), func(w, h int) error { sizes <- [2]int{w, h}; return nil })
	defer stop()
	for _, size := range [][2]int{{80, 24}, {160, 48}, {72, 20}, {120, 32}} {
		if err := pty.Setsize(master, &pty.Winsize{Cols: uint16(size[0]), Rows: uint16(size[1])}); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-sizes:
			if got != size {
				t.Fatalf("resize %v, want %v", got, size)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missed resize")
		}
	}
}
