package runner

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDataDirLockIsExclusiveAndWaits(t *testing.T) {
	for _, contenders := range []int{1, 3, 8} {
		t.Run(fmt.Sprint(contenders), func(t *testing.T) { checkDataDirLockIsExclusiveAndWaits(t, contenders) })
	}
}

func checkDataDirLockIsExclusiveAndWaits(t *testing.T, contenders int) {
	dir := t.TempDir()
	release, err := lockDataDir(t.Context(), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range contenders {
		if _, err := lockDataDir(t.Context(), dir, 0); !errors.Is(err, errLocked) {
			t.Fatalf("second lock = %v, want errLocked", err)
		}
	}
	time.AfterFunc(150*time.Millisecond, release)
	release2, err := lockDataDir(t.Context(), dir, 5*time.Second)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	release2()
}

func TestRunnerClearsSecrets(t *testing.T) {
	for mask := range 4 {
		names := []string{"WADA_PASSWORD", "WADA_RELAY_TOKEN"}
		for i, name := range names {
			value := ""
			if mask&(1<<i) != 0 {
				value = "example"
			}
			t.Setenv(name, value)
		}
		// An invalid prefix stops startup before opening a listener.
		if err := Run([]string{"--data-dir", t.TempDir(), "--branch-prefix", "team..work"}); err == nil {
			t.Fatal("invalid branch prefix accepted")
		}
		for _, name := range names {
			if _, ok := os.LookupEnv(name); ok {
				t.Errorf("%s still set", name)
			}
		}
	}
}
