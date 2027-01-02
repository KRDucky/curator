package migrate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/profile"
)

func TestReferenceProfiles(t *testing.T) {
	root := os.Getenv("CURATOR_REFERENCE_PROFILES")
	if root == "" {
		t.Skip("set CURATOR_REFERENCE_PROFILES to exported clean Sonarr and Radarr quality profiles")
	}
	for _, app := range cf.Apps {
		data, err := os.ReadFile(filepath.Join(root, string(app)+"-profiles.json"))
		must(t, err)
		var ps []sourceProfile
		must(t, json.Unmarshal(data, &ps))
		if len(ps) != 6 {
			t.Fatal(len(ps))
		}
		for _, x := range ps {
			p, err := x.convert(app, nil)
			if err != nil {
				t.Fatalf("%s %s: %v", app, x.Name, err)
			}
			if p.Settings.UpgradeUntil == "" {
				t.Errorf("%s %s cutoff", app, x.Name)
			}
		}
	}
}

func TestCopyProfiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/customformat":
			fmt.Fprint(w, `[{"name":"Group","id":2,"includeCustomFormatWhenRenaming":false,"specifications":[{"name":"Group","implementation":"ReleaseGroupSpecification","fields":[{"name":"value","value":"^Example$"}],"negate":false,"required":true}]}]`)
		case "/api/v3/qualityprofile":
			fmt.Fprint(w, `[{"id":1,"name":"HD","upgradeAllowed":true,"minUpgradeFormatScore":1,"cutoff":1000,"items":[{"quality":{"id":1},"allowed":false},{"id":1000,"name":"WEB","allowed":true,"items":[{"quality":{"id":3}},{"quality":{"id":18}}]}],"formatItems":[{"format":2,"score":-100}]}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	for range 2 {
		set, err := ReadProfiles(ctx, Source{URL: server.URL, App: "radarr"}, "key")
		must(t, err)
		ids, err := set.Save(ctx, d)
		must(t, err)
		p, err := profile.NewStore(d, nil).Get(ctx, ids["1"])
		must(t, err)
		if p.Settings.Qualities[0].Name != "WEB" || p.Settings.UpgradeUntil != "WEB" || len(p.Scores) != 1 || p.Scores[0].Value() != -100 {
			t.Fatal(p)
		}
	}
	store := profile.NewStore(d, nil)
	ps, err := store.List(ctx, cf.Radarr)
	must(t, err)
	fs, err := store.Formats(ctx, cf.Radarr)
	must(t, err)
	if len(ps) != 1 || len(fs) != 1 {
		t.Fatal(len(ps), len(fs))
	}
}
