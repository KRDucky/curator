package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestOfferProjection(t *testing.T) {
	var o search.Offer
	o.Decision.Release.Name = "Example"
	o.Decision.Release.Hash = "hidden-hash"
	for _, kind := range []decision.CheckKind{decision.CheckTitle, decision.CheckEpisodes, decision.CheckQuality} {
		o.Decision.Checks = []decision.Check{{Kind: kind, Outcome: decision.Failed}}
		row := offerRow(o)
		raw, err := json.Marshal(row)
		if err != nil || strings.Contains(string(raw), "hidden-hash") || row["allowed"] != kind.Overridable() {
			t.Fatal("unsafe offer")
		}
	}
}

// The browser shows how a score came about and what it was compared with,
// without the formats that didn't match or where the file is.
func TestOfferExplainsItsScore(t *testing.T) {
	format := func(name string, score int, outcome customformat.Outcome, counted bool, not string) decision.FormatScore {
		f := decision.FormatScore{Score: score, Counted: counted, NotCountedReason: not}
		f.Name, f.Outcome, f.Reason = name, outcome, "why "+name
		return f
	}
	var o search.Offer
	o.Decision.Score, o.Decision.ScoreLow, o.Decision.ScoreHigh = 1700, 1700, 1800
	o.Decision.Release.Quality = "bluray-1080p"
	o.Decision.Release.Languages = []string{"japanese"}
	o.Decision.Formats = []decision.FormatScore{
		format("Tier 1", 1700, customformat.Met, true, ""),
		format("Tier 2", 900, customformat.Met, false, "Tier 1 counts instead"),
		format("Repack", 5, customformat.NotMet, false, ""),
		format("10-bit", 100, customformat.Undecided, false, ""),
	}
	o.Decision.Files = []decision.FileTrace{{Path: "/data/anime/Show/Show - 01.mkv", Quality: "webdl-1080p", Score: 1300}}
	raw, err := json.Marshal(offerRow(o))
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Quality   string
		Languages []string
		Low, High int
		Formats   []struct {
			Name, Why          string
			Score              int
			Counted, Undecided bool
		}
		Files []struct {
			Name, Quality string
			Score         int
		}
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	if len(row.Formats) != 3 || !row.Formats[0].Counted || row.Formats[1].Why != "Tier 1 counts instead" || !row.Formats[2].Undecided {
		t.Fatalf("formats: %s", raw)
	}
	if row.Quality != "Bluray-1080p" || len(row.Languages) != 1 || row.Languages[0] != "Japanese" || row.High != 1800 {
		t.Fatalf("release: %s", raw)
	}
	if len(row.Files) != 1 || row.Files[0].Name != "Show - 01.mkv" || row.Files[0].Score != 1300 || strings.Contains(string(raw), "/data/") {
		t.Fatalf("file: %s", raw)
	}
}

func TestSearchControls(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.Searches = search.NewService(search.NewStore(d, keys), nil, nil, nil, nil)
	call := func(body, path string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := httptest.NewRecorder()
		if err := a.searches(w, httptest.NewRequest(method, "/api/v1/searches"+path, strings.NewReader(body))); err != nil || w.Code != status {
			t.Fatal(err, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(call("", "", 200), `"automatic":false`) {
		t.Fatal("automation should start disabled")
	}
	call(`{"action":"automatic"}`, "", 400)
	call(`{"action":"automatic","enabled":true}`, "", 200)
	if !strings.Contains(call("", "", 200), `"automatic":true`) {
		t.Fatal("setting did not persist")
	}
	call(`{"action":"automatic","enabled":false}`, "", 200)
	call(`{"action":"choose"}`, "", 400)
	call("", "?id="+uuid.NewString(), 404)
	id := testMovie(t, d, "12")
	var queued struct{ ID uuid.UUID }
	if err := json.Unmarshal([]byte(call(`{"action":"choose","title":"`+id.String()+`"}`, "", 202)), &queued); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("", "?id="+queued.ID.String(), 200), `"Trigger":"choose"`) {
		t.Fatal("wrong search mode")
	}
	if !strings.Contains(call("", "", 200), "Example") {
		t.Fatal("missing search history")
	}

	_, err = d.Bun.ExecContext(t.Context(), `INSERT INTO downloads(id,title_name,library,release_name,protocol,indexer,state,reason,item_id,hash)
 SELECT gen_random_uuid(),'Example','movies','Release '||i,'usenet','Local','failed','Offline','hidden-id','hidden-hash' FROM generate_series(1,51) i`)
	if err != nil {
		t.Fatal(err)
	}
	page := func(params string, want int, more bool) string {
		t.Helper()
		var data struct {
			Downloads []downloadRow
			More      bool
		}
		raw := call("", params, 200)
		if strings.Contains(raw, "hidden-") || json.Unmarshal([]byte(raw), &data) != nil || len(data.Downloads) != want || data.More != more {
			t.Fatalf("bad download page for %s", params)
		}
		if want == 0 {
			return ""
		}
		return data.Downloads[want-1].ID.String()
	}
	cursor := page("?group=attention", 50, true)
	page("?before="+cursor, 1, false)
	page("?filter=ReLEase+51", 1, false)
	page("?group=active", 0, false)
	page("?filter=%25", 0, false)
	call("", "?before=no", 400)
	call("", "?group=bad", 400)

	a.Importer = importer.NewService(importer.Config{DB: d, Downloads: a.Searches.Store()})
	call(`{"action":"remove"}`, "", 400)
	for state, op := range map[string]string{"blocked": "retry", "seeding": "importNow"} {
		id := uuid.New()
		_, err = d.Bun.ExecContext(t.Context(), `INSERT INTO downloads(id,title_name,library,release_name,protocol,indexer,state,reason,item_id,path)
 VALUES(?,'Example','movies','Test','torrent','Local',?,'Wait','item','/private/download')`, id, state)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(call("", "?group=active", 200), "/private/download") {
			t.Fatal("path disclosed")
		}
		call(`{"action":"remove","files":true,"download":"`+id.String()+`","confirmTitle":"Wrong"}`, "", 400)
		body := `{"action":"` + op + `","download":"` + id.String() + `"}`
		call(body, "", 200)
		call(body, "", 404)
		call(`{"action":"remove","download":"`+id.String()+`"}`, "", 404)
	}
}
