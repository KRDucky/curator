package logging

import (
	"bytes"
	"strings"
	"testing"
)

func TestFormatChangesWhileRunning(t *testing.T) {
	var out bytes.Buffer
	log, format := New(&out, "text", false)
	kept := log.With("job", "scan").WithGroup("g")
	last := func() string {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return lines[len(lines)-1]
	}
	kept.Info("one", "n", 1)
	if got := last(); !strings.Contains(got, "msg=one job=scan g.n=1") {
		t.Error("text:", got)
	}
	// Loggers that were made before the change follow it too.
	format.Set("json")
	kept.Info("two", "n", 2)
	if got := last(); !strings.Contains(got, `"msg":"two","job":"scan","g":{"n":2}`) || format.String() != "json" {
		t.Error("json:", got, format)
	}
	format.Set("text")
	log.Info("three")
	if got := last(); !strings.Contains(got, "msg=three") {
		t.Error("back to text:", got)
	}
}
