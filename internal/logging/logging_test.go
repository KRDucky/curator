package logging

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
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

// overlap notices a Write that starts before another has ended.
type overlap struct {
	busy sync.Mutex
	t    *testing.T
}

func (o *overlap) Write(b []byte) (int, error) {
	if !o.busy.TryLock() {
		o.t.Error("two records were written at once")
		return len(b), nil
	}
	defer o.busy.Unlock()
	time.Sleep(100 * time.Microsecond)
	return len(b), nil
}

func TestBothFormatsTakeTurns(t *testing.T) {
	log, format := New(&overlap{t: t}, "text", false)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for i := range 50 {
				format.Set([]string{"text", "json"}[i%2])
				log.Info("x")
			}
		})
	}
	wg.Wait()
}
