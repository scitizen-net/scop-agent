package main

import (
	"path/filepath"
	"testing"
)

func TestInstanceLockExclusiveAndReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instance.lock")
	first, ok, err := lockInstanceFile(path)
	if err != nil || !ok {
		t.Fatalf("first lock: %v %v", ok, err)
	}
	defer first.Close()
	second, ok, err := lockInstanceFile(path)
	if second != nil {
		second.Close()
	}
	if err != nil || ok {
		t.Fatalf("duplicate lock: %v %v", ok, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	third, ok, err := lockInstanceFile(path)
	if err != nil || !ok {
		t.Fatalf("lock after release: %v %v", ok, err)
	}
	third.Close()
}
