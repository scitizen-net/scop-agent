package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateClientLogPreservesOpenAppendHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client.log")
	original := strings.Repeat("previous log\n", 100)
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("previous archive"), 0600); err != nil {
		t.Fatal(err)
	}
	stderr, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	if err := rotateClientLog(path); err != nil {
		t.Fatal(err)
	}
	if _, err := stderr.WriteString("runtime error\n"); err != nil {
		t.Fatalf("append handle no longer works after rotation: %v", err)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != "runtime error\n" {
		t.Fatalf("runtime error must remain in current client.log, got %q", current)
	}
	archived, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if string(archived) != original {
		t.Fatalf("rotated client.log contents differ")
	}
	older, err := os.ReadFile(path + ".2")
	if err != nil {
		t.Fatal(err)
	}
	if string(older) != "previous archive" {
		t.Fatalf("old archive was not preserved")
	}
}
