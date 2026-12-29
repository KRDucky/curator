package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMountChecks(t *testing.T) {
	base := t.TempDir()
	from, to := filepath.Join(base, "downloads"), filepath.Join(base, "library")
	for _, p := range []string{from, to} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	result := checkMounts(from, to)
	if !result.Hardlinks || result.Reason != "" {
		t.Fatal(result)
	}
	for _, p := range []string{from, to} {
		entries, err := os.ReadDir(p)
		if err != nil || len(entries) != 0 {
			t.Fatal(entries, err)
		}
	}
	if rootIssue(from) == "" {
		t.Fatal("empty root")
	}
	if err := os.WriteFile(filepath.Join(to, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if msg := rootIssue(to); msg != "" {
		t.Fatal(msg)
	}
	if r := checkMounts(filepath.Join(from, "gone"), to); r.Hardlinks || r.Reason == "" {
		t.Fatal(r)
	}
}

func TestProbeTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, ok := probe(ctx, func() bool { <-release; return true }); ok {
		t.Fatal("late result")
	}
}
