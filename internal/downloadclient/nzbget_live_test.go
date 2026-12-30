package downloadclient

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveNzbget runs against real programs. CURATOR_TEST_NZBGET names a file:
// a JSON list of {name, url, username, password, readKey, container, files},
// with files where /downloads of the container is seen here, and nzbs, a
// folder with the NZBs of docs/BETA-2-HANDOFF.md.
func TestLiveNzbget(t *testing.T) {
	path := os.Getenv("CURATOR_TEST_NZBGET")
	if path == "" {
		t.Skip("set CURATOR_TEST_NZBGET to try real NZBGet and Weaver containers")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all []struct{ Name, URL, Username, Password, ReadKey, Container, Files, NZBs string }
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			dial := func(password string) api {
				a, err := connect(Connection{Kind: NZBGet, Name: p.Name, URL: p.URL, Username: p.Username, Password: password}, "Curator/test")
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			a := dial(p.Password)
			if v, err := a.version(ctx); err != nil || !strings.HasPrefix(v, p.Name) {
				t.Fatal(v, err)
			} else {
				t.Log(v)
			}
			if c, err := a.categories(ctx); err != nil || len(c) == 0 {
				t.Error(c, err)
			}
			if f, err := a.folder(ctx); err != nil || !strings.HasPrefix(f, "/downloads/") {
				t.Error(f, err)
			}
			_, err := dial("wrong").version(ctx)
			wantError(t, err, LoginRefused, "refused")

			release := func(file, name string) Release {
				b, err := os.ReadFile(filepath.Join(p.NZBs, file+".nzb"))
				if err != nil {
					t.Fatal(err)
				}
				return Release{Name: name, Data: b}
			}
			add := func(file, name string, existed bool) string {
				t.Helper()
				got, err := a.add(ctx, release(file, name), "curator-tv", true)
				if err != nil || got.Existed != existed {
					t.Fatalf("%s: %+v %v", file, got, err)
				}
				return got.ID
			}
			item := func(id string) (Item, bool) {
				t.Helper()
				items, err := a.items(ctx, []string{id})
				if err != nil {
					t.Fatal(err)
				}
				it, ok := items[id]
				return it, ok
			}
			wait := func(id string, want State) Item {
				t.Helper()
				var it Item
				var seen []State
				for end := time.Now().Add(50 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
					it, _ = item(id)
					if len(seen) == 0 || seen[len(seen)-1] != it.State {
						seen = append(seen, it.State)
					}
					if it.State == want {
						t.Log(it.Name, seen, it.Reason, it.Path)
						return it
					}
				}
				t.Fatalf("%+v after %v, want %s", it, seen, want)
				return it
			}
			local := func(it Item) string { return filepath.Join(p.Files, strings.TrimPrefix(it.Path, "/downloads")) }

			// What an earlier run left.
			for _, f := range []string{"Slow", "Plain", "Good", "Repair", "Broken", "Secret", "Missing", "Again"} {
				for {
					id, err := a.(*nzbget).find(ctx, mark(release(f, f).Data), "curator-tv")
					if err != nil {
						t.Fatal(err)
					}
					if id == "" {
						break
					}
					if err := a.remove(ctx, id, true); err != nil {
						t.Fatal(err)
					}
				}
			}

			if p.ReadKey != "" {
				_, err := dial(p.ReadKey).add(ctx, release("Plain", "Plain"), "curator-tv", true)
				wantError(t, err, LoginRefused, "Control the queue")
			}

			// The interrupted download.
			slow := add("Slow", "Slow", false)
			wait(slow, Downloading)
			for _, args := range [][]string{{"kill", p.Container}, {"start", p.Container}} {
				if out, err := exec.Command("docker", append([]string{"--context", "default"}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if a.ready(ctx, "curator-tv") == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatal("it doesn't come up again")
				}
			}
			if id := add("Slow", "Slow", true); id != slow {
				t.Errorf("after a crash it's %s, before %s", id, slow)
			}

			plain, good, repair := add("Plain", `Pläin: "東京" [1080p]`, false), add("Good", "Good", false), add("Repair", "Repair", false)
			bad := map[string]string{"password": add("Secret", "Secret", false), "missing": add("Missing", "Missing", false)}
			broken := add("Broken", "Broken", false)
			for _, id := range []string{plain, good, repair} {
				it := wait(id, Completed)
				if es, err := os.ReadDir(local(it)); err != nil || len(es) == 0 || !isNamed(it) || it.Shared {
					t.Errorf("%+v holds %v %v", it, es, err)
				}
			}
			for reason, id := range bad {
				if it := wait(id, Failed); !strings.Contains(it.Reason, reason) {
					t.Errorf("%+v, want %q", it, reason)
				}
			}
			wait(broken, Failed)

			// A finished one leaves the client; its files stay, whether asked or not.
			for id, files := range map[string]bool{good: true, repair: false} {
				dir := local(wait(id, Completed))
				if err := a.remove(ctx, id, files); err != nil {
					t.Error(err)
				}
				time.Sleep(2 * time.Second) // Weaver cleans up later
				if es, err := os.ReadDir(dir); err != nil || len(es) == 0 {
					t.Errorf("the client deleted finished files: %v %v", es, err)
				}
				if it, ok := item(id); ok {
					t.Errorf("still there: %+v", it)
				}
			}
			// What failed can be taken again; what is there can't.
			if id := add("Missing", "Missing", false); id == bad["missing"] {
				t.Error("the failed one was taken for a new one")
			}
			if id := add("Plain", "Plain", true); id != plain {
				t.Error("another ID for the same download")
			}
			wantError(t, a.remove(ctx, bad["password"], false), Misconfigured, "deletes the files")
			if err := a.remove(ctx, bad["password"], true); err != nil {
				t.Error(err)
			}
			// Another job of the same name.
			twin := wait(add("Again", `Pläin: "東京" [1080p]`, false), Completed)
			if it := wait(plain, Completed); (it.Path == twin.Path) != twin.Shared || it.Shared != twin.Shared {
				t.Errorf("shared wrong: %+v and %+v", it, twin)
			}
			if err := a.remove(ctx, slow, true); err != nil {
				t.Error(err)
			}
			if _, ok := item(slow); ok {
				t.Error("the interrupted one is still there")
			}
			if err := a.remove(ctx, slow, true); err != nil {
				t.Error("removing it again:", err)
			}
		})
	}
}

// isNamed: Weaver adds a number if the folder was there.
func isNamed(it Item) bool {
	name, _, _ := strings.Cut(filepath.Base(it.Path), ".#")
	return name == it.Name
}
