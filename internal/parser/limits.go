package parser

import (
	"time"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

// Limits on untrusted input. Names come from indexers, download clients and
// the file system, so every full parse is bounded in length, in time and in
// the size of what it returns.

const (
	// parseBudget bounds the pattern search of one parse call (a name, or
	// every name a path parse tries). Real names take a few milliseconds at
	// most; a crafted name that keeps patterns busy for this long is
	// reported as not recognised. Each single match is also bounded by
	// rx.Timeout, so the current match may finish its bounded retries.
	// Race-detector builds get rx.RaceSlowdown times as long.
	parseBudget = 200 * time.Millisecond * rx.RaceSlowdown

	// maxEpisodeSpan is the most episode or absolute episode numbers one
	// name may expand to ("01-12" is 12). The longest real batches have a
	// few hundred; "ep00001 ep99999" would allocate 99,999.
	maxEpisodeSpan = 1000

	// maxSeasonSpan is the most seasons one name may expand to ("S01-S05"
	// is 5).
	maxSeasonSpan = 100
)

// tooLong reports whether a name is over MaxNameLength characters.
func tooLong(name string) bool { return utf8.RuneCountInString(name) > MaxNameLength }

// parseDeadline is shared by the attempts to parse a path. A single
// descheduling pause can exhaust an entire wall-clock budget on a NAS with
// a CPU quota. Charge at most one match budget for each gap between checks,
// but always stop starting new patterns after one second elapsed.
type parseDeadline struct {
	last, stop time.Time
	left       time.Duration
}

func newDeadline() *parseDeadline {
	now := time.Now()
	return &parseDeadline{last: now, stop: now.Add(time.Second), left: parseBudget}
}

func expired(d *parseDeadline) bool { return d != nil && d.spent(time.Now()) }

func (d *parseDeadline) spent(now time.Time) bool {
	d.left -= min(now.Sub(d.last), rx.Timeout*rx.RaceSlowdown)
	d.last = now
	return d.left <= 0 || !now.Before(d.stop)
}
