package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareTempIsIsolatedByDatabase(t *testing.T) {
	root := t.TempDir()
	a, err := prepareTemp(filepath.Join(root, "first.db"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := prepareTemp(filepath.Join(root, "second.db"))
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("databases share temporary directory")
	}
	file := filepath.Join(b, "teletransfer-active")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareTemp(filepath.Join(root, "first.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("removed another database's file: %v", err)
	}
}
