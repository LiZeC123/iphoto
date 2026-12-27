package applock

import (
	"errors"
	"testing"

	"iphoto/internal/config"
)

func TestSecondAcquireIsRejectedAndReleaseAllowsAgain(t *testing.T) {
	paths, err := config.LoadFromBase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	first, err := Acquire(paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(paths); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Acquire err=%v, want ErrLocked", err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	again, err := Acquire(paths)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	again.Release()
}
