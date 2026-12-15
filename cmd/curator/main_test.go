package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "curator ") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestInvalidConfigExitsWithReadableError(t *testing.T) {
	t.Setenv("DATABASE_URL", "mysql://nope")
	t.Setenv("CURATOR_PORT", "99999")
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, s := range []string{"invalid configuration", "DATABASE_URL", "CURATOR_PORT"} {
		if !strings.Contains(errOut.String(), s) {
			t.Errorf("stderr %q does not mention %q", errOut.String(), s)
		}
	}
}

func TestUnknownFlag(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--nope"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
}
