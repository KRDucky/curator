package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/probe"
)

type fakeProbe struct {
	seen []string
	do   func(path string) (probe.Info, error)
}

func (p *fakeProbe) File(_ context.Context, path string) (probe.Info, error) {
	p.seen = append(p.seen, path)
	return p.do(path)
}

func probeFixture(t *testing.T) (*fixture, *Service, *fakeProbe, func() MediaFile, string) {
	t.Helper()
	f, svc, _ := adoptFixture(t)
	dir := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	touch(t, dir, "The Office (US) - S01E01.mkv")
	r, err := svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Files != 1 {
		t.Fatal(r, err)
	}
	p := &fakeProbe{do: func(string) (probe.Info, error) {
		return probe.Info{Container: "matroska,webm", Video: &probe.Video{Codec: "av1", Width: 1920, Height: 1080}}, nil
	}}
	svc.prober = p
	return f, svc, p, func() MediaFile {
		t.Helper()
		files, err := f.lib.Files(f.ctx, r.Title.ID)
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		return files[0]
	}, filepath.Join(dir, "The Office (US) - S01E01.mkv")
}

func TestProbeIsStoredUntilTheFileChanges(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	if i := file().Probed(); i != nil {
		t.Fatal("probed before it was", i)
	}
	for range 2 {
		if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if i := file().Probed(); i == nil || i.Video.Codec != "av1" || file().ProbeNeeded || len(p.seen) != 1 {
		t.Fatalf("%+v, asked %v", file(), p.seen)
	}
	if _, err := f.db.Bun.NewRaw(`UPDATE media_files SET parsed=jsonb_set(parsed, '{quality}', '"webdl-1080p"') WHERE id=?`, file().ID).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := f.lib.BrowseFiles(f.ctx, file().TitleID)
	if err != nil || len(rows) != 1 || rows[0].Quality != "webdl-1080p" || !strings.Contains(string(rows[0].Probe), `"av1"`) || rows[0].ProbeNeeded {
		t.Errorf("%+v %v", rows, err)
	}
	if err := os.WriteFile(path, []byte("another file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RescanTitle(f.ctx, file().TitleID); err != nil {
		t.Fatal(err)
	}
	if !file().ProbeNeeded || file().Probed() != nil {
		t.Errorf("an old probe counts for a changed file: %+v", file())
	}
	rows, err = f.lib.BrowseFiles(f.ctx, file().TitleID)
	if err != nil || len(rows) != 1 || !rows[0].ProbeNeeded || len(rows[0].Probe) != 0 {
		t.Errorf("%+v %v", rows, err)
	}
}

func TestProbeOfAFileThatIsBeingWritten(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	good := p.do
	p.do = func(s string) (probe.Info, error) {
		_ = os.WriteFile(path, []byte("still growing"), 0o644)
		return good(s)
	}
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if m := file(); !m.ProbeNeeded || m.Probed() != nil || len(p.seen) != 1 {
		t.Errorf("%+v, asked %d times", m, len(p.seen))
	}
}

func TestProbeFailures(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	at := now
	svc.now = func() time.Time { return at }
	run := func(asked int) {
		t.Helper()
		before := len(p.seen)
		if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
		if n := len(p.seen) - before; n != asked {
			t.Errorf("asked %d times, want %d", n, asked)
		}
	}
	p.do = func(string) (probe.Info, error) { return probe.Info{}, &probe.Error{Reason: "not allowed"} }
	run(1)
	if m := file(); !m.ProbeNeeded || m.ProbeError != "not allowed" {
		t.Errorf("%+v", m)
	}
	run(0) // it waits
	at = at.Add(2 * time.Hour)
	p.do = func(string) (probe.Info, error) { return probe.Info{}, &probe.Error{Reason: "damaged", Broken: true} }
	run(1)
	if m := file(); m.ProbeNeeded || m.ProbeError != "damaged" || m.Probed() != nil {
		t.Errorf("%+v", m)
	}
	at = at.Add(48 * time.Hour)
	run(0) // as long as it stays as it is
	if err := os.WriteFile(path, []byte("repaired"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RescanTitle(f.ctx, file().TitleID); err != nil {
		t.Fatal(err)
	}
	p.do = func(string) (probe.Info, error) { return probe.Info{Container: "avi"}, nil }
	run(1)
	if m := file(); m.ProbeNeeded || m.ProbeError != "" || m.Probed() == nil {
		t.Errorf("%+v", m)
	}
}

// Without ffprobe every file would fail, and none of them is to blame.
func TestProbeProgramMissingBlamesNoFile(t *testing.T) {
	f, svc, p, file, _ := probeFixture(t)
	p.do = func(string) (probe.Info, error) { return probe.Info{}, errors.New("ffprobe couldn't be started") }
	if err := svc.probeFiles(f.ctx, time.Minute); err == nil || !strings.Contains(err.Error(), "couldn't be started") {
		t.Error(err)
	}
	if m := file(); !m.ProbeNeeded || m.ProbeError != "" {
		t.Errorf("%+v", m)
	}
}

func TestProbeStaysInTheLibrary(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	outside := filepath.Join(t.TempDir(), "secret")
	if err := errors.Join(os.WriteFile(outside, []byte("x"), 0o644), os.Remove(path), os.Symlink(outside, path)); err != nil {
		t.Fatal(err)
	}
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if m := file(); len(p.seen) != 0 || !m.ProbeNeeded || m.ProbeError == "" {
		t.Errorf("asked about %v; %+v", p.seen, m)
	}
}

// A rescan can record a replacement while the old file is still being read.
func TestProbeOfAReplacedFileIsNotStored(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	for name, result := range map[string]error{"read": nil, "damaged": &probe.Error{Reason: "damaged", Broken: true}} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.lib.db.NewUpdate().Model((*MediaFile)(nil)).Set("probe_needed = true").Where("true").Exec(f.ctx); err != nil {
				t.Fatal(err)
			}
			old := file()
			conf, err := f.lib.Confiner(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			p.do = func(string) (probe.Info, error) {
				// Stands for the moment after the last look at the file.
				_, err := f.lib.db.NewUpdate().Model((*MediaFile)(nil)).Set("size = size + 1, modified_at = modified_at + interval '1 minute'").
					Where("id = ?", old.ID).Exec(f.ctx)
				if err != nil {
					t.Error(err)
				}
				return probe.Info{Container: "old"}, result
			}
			if err := svc.probeFile(f.ctx, conf, old); err != nil {
				t.Fatal(err)
			}
			if m := file(); !m.ProbeNeeded || m.Probed() != nil || m.ProbeError != "" || m.Size != old.Size+1 {
				t.Errorf("an old file's result is stored for its replacement %s: %+v", path, m)
			}
		})
	}
}

func TestChangedFileIsProbedWithoutWaiting(t *testing.T) {
	for _, returned := range []bool{false, true} {
		f, svc, p, file, path := probeFixture(t)
		rescan := func() {
			t.Helper()
			if _, err := svc.RescanTitle(f.ctx, file().TitleID); err != nil {
				t.Fatal(err)
			}
		}
		good := p.do
		p.do = func(string) (probe.Info, error) { return probe.Info{}, &probe.Error{Reason: "damaged", Broken: true} }
		if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
		if returned {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			rescan()
		}
		if err := os.WriteFile(path, []byte("a good copy"), 0o644); err != nil {
			t.Fatal(err)
		}
		rescan()
		if m := file(); !m.ProbeNeeded || m.ProbeError != "" || !m.ProbeAfter.IsZero() {
			t.Errorf("returned %v: the old failure still counts: %+v", returned, m)
		}
		p.do = good
		if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
		if file().Probed() == nil {
			t.Errorf("returned %v: not read again at once: %+v", returned, file())
		}
	}
}

func TestProbeRecordsTheFileItRead(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	if err := os.WriteFile(path, []byte("changed since the last rescan"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	r, err := svc.RescanTitle(f.ctx, file().TitleID)
	if err != nil || r.Changed != 0 || file().ProbeNeeded || len(p.seen) != 1 {
		t.Errorf("%+v %v %+v", r, err, file())
	}
}

func TestProbeLeavesOutWhatIsNoFile(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	if err := errors.Join(os.Remove(path), os.Mkdir(path, 0o755)); err != nil {
		t.Fatal(err)
	}
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if m := file(); len(p.seen) != 0 || m.ProbeError != "it isn't a regular file" {
		t.Errorf("asked about %v; %+v", p.seen, m)
	}
	if _, err := svc.RescanTitle(f.ctx, file().TitleID); err != nil {
		t.Fatal(err)
	}
	before := file()
	svc.now = func() time.Time { return now.Add(1000 * time.Hour) }
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if m := file(); m.MissingSince.IsZero() || !m.ProbeAfter.Equal(before.ProbeAfter) {
		t.Errorf("a missing file was looked at: %+v", m)
	}
}

func TestProbeResultReplacesTheOneBefore(t *testing.T) {
	f, svc, p, file, path := probeFixture(t)
	at, good := now, p.do
	svc.now = func() time.Time { return at }
	run := func() MediaFile {
		t.Helper()
		if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
		return file()
	}
	p.do = func(string) (probe.Info, error) { return probe.Info{}, &probe.Error{Reason: "busy"} }
	run()
	at, p.do = at.Add(2*time.Hour), good
	if m := run(); m.Probed() == nil || m.ProbeError != "" || !m.ProbeAfter.IsZero() {
		t.Errorf("read, but still %+v", m)
	}
	if err := os.WriteFile(path, []byte("a damaged copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RescanTitle(f.ctx, file().TitleID); err != nil {
		t.Fatal(err)
	}
	p.do = func(string) (probe.Info, error) { return probe.Info{}, &probe.Error{Reason: "damaged", Broken: true} }
	if m := run(); m.ProbeNeeded || m.Probed() != nil || m.ProbeError != "damaged" {
		t.Errorf("a damaged file has the properties of the one before: %+v", m)
	}
}

// A slow file can outlast the time to the next run. Two runs would read the
// same file, and a failure of one could clear what the other stored.
func TestProbeRunsDoNotOverlap(t *testing.T) {
	f, svc, p, file, _ := probeFixture(t)
	reading, finish := make(chan struct{}), make(chan struct{})
	p.do = func(string) (probe.Info, error) {
		if len(p.seen) > 1 {
			return probe.Info{}, &probe.Error{Reason: "too slow"}
		}
		close(reading)
		<-finish
		return probe.Info{Video: &probe.Video{Codec: "av1"}}, nil
	}
	done := make(chan error)
	go func() { done <- svc.probeFiles(f.ctx, time.Minute) }()
	<-reading
	if err := svc.probeFiles(f.ctx, time.Minute); err != nil {
		t.Error(err)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Error(err)
	}
	if m := file(); m.Probed() == nil || m.ProbeError != "" || len(p.seen) != 1 {
		t.Errorf("read %d times: %+v", len(p.seen), m)
	}
}
