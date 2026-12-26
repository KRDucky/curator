package customformat

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
)

func title(name, pattern string) Condition {
	return Condition{Name: name, Type: TypeReleaseTitle, Pattern: pattern}
}

func guideFormat() Format {
	return Format{ID: db.NewID(), App: Radarr, Origin: TRaSH, GuideID: "abc",
		Definition: Definition{Name: "AV1", Conditions: []Condition{title("AV1", `\bAV1\b`)}}}
}

func TestAppFor(t *testing.T) {
	for lib, want := range map[metadata.Library]App{
		metadata.LibraryTV: Sonarr, metadata.LibraryAnime: Sonarr,
		metadata.LibraryMovies: Radarr, metadata.LibraryAnimeMovies: Radarr,
	} {
		if got := AppFor(lib); got != want {
			t.Errorf("%s: %s, want %s", lib, got, want)
		}
	}
}

func TestEffectiveKeepsEditsApart(t *testing.T) {
	f := guideFormat()
	if f.Edited() {
		t.Error("a fresh guide format counts as edited")
	}
	if !reflect.DeepEqual(f.Effective(), f.Definition) {
		t.Error("unedited format differs from the guide's")
	}
	f.Edits = &Edits{Name: ptr("My AV1"), Conditions: []Condition{title("AV1", "mine")}}
	// A guide update replaces Definition only.
	f.Definition = Definition{Name: "AV1 v2", IncludeWhenRenaming: true, Conditions: []Condition{title("AV1", "theirs")}}
	got := f.Effective()
	if got.Name != "My AV1" || got.Conditions[0].Pattern != "mine" || !got.IncludeWhenRenaming {
		t.Errorf("effective %+v", got)
	}
	if f.Definition.Name != "AV1 v2" || f.Definition.Conditions[0].Pattern != "theirs" || !f.Edited() {
		t.Errorf("the guide's values were touched: %+v", f.Definition)
	}
}

func TestFormatValidate(t *testing.T) {
	if err := guideFormat().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Format)
		want   string
	}{
		"app":                {func(f *Format) { f.App = "x" }, "app"},
		"origin":             {func(f *Format) { f.Origin = "x" }, "origin"},
		"guide without ID":   {func(f *Format) { f.GuideID = "" }, "guide ID"},
		"user with guide ID": {func(f *Format) { f.Origin = User }, "guide ID"},
		"user with edits":    {func(f *Format) { f.Origin, f.GuideID, f.Edits = User, "", &Edits{Name: ptr("x")} }, "edits"},
		"no name":            {func(f *Format) { f.Definition.Name = " " }, "name"},
		"emptied by an edit": {func(f *Format) { f.Edits = &Edits{Name: ptr("")} }, "name"},
		"no conditions":      {func(f *Format) { f.Definition.Conditions = nil }, "every release"},
		"no pattern":         {func(f *Format) { f.Definition.Conditions[0].Pattern = "" }, "pattern"},
		"stray field":        {func(f *Format) { f.Definition.Conditions[0].Resolution = 1080 }, "belong"},
		"bad type":           {func(f *Format) { f.Definition.Conditions[0].Type = "x" }, "type"},
		"unsupported without reason": {func(f *Format) {
			f.Definition.Conditions[0] = Condition{Name: "x", Type: TypeUnsupported, Raw: json.RawMessage(`{}`)}
		}, "reason"},
		"size limits crossed": {func(f *Format) {
			f.Definition.Conditions[0] = Condition{Name: "x", Type: TypeSize, Min: ptr(int64(2)), Max: ptr(int64(1))}
		}, "maximum"},
		"year without limits": {func(f *Format) { f.Definition.Conditions[0] = Condition{Name: "x", Type: TypeYear} }, "minimum"},
	} {
		f := guideFormat()
		tc.change(&f)
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
}

// Both the guide's version and the user's edits must suit the app.
func TestFormatConditionsSuitTheApp(t *testing.T) {
	edition := []Condition{{Name: "e", Type: TypeEdition, Pattern: "x"}}
	pack := []Condition{{Name: "p", Type: TypeReleaseType, ReleaseType: "season_pack"}}
	for _, tc := range []struct {
		app         App
		good, wrong []Condition
	}{{Radarr, edition, pack}, {Sonarr, pack, edition}} {
		f := guideFormat()
		f.App, f.Definition.Conditions = tc.app, tc.good
		if err := f.Validate(); err != nil {
			t.Errorf("%s: %v", tc.app, err)
		}
		f.Edits = &Edits{Conditions: tc.wrong}
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), tc.app.Name()+" has no") {
			t.Errorf("%s: edits gave %v", tc.app, err)
		}
		f.Edits, f.Definition.Conditions = &Edits{Conditions: tc.good}, tc.wrong
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), tc.app.Name()+" has no") {
			t.Errorf("%s: the guide's version gave %v", tc.app, err)
		}
	}
}

func TestFormatStored(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	for _, tc := range roundTrips {
		def, err := ParseArr(tc.app, []byte(tc.json))
		if err != nil {
			t.Fatal(err)
		}
		in := Format{ID: db.NewID(), App: tc.app, Origin: Dictionarry, GuideID: tc.name, Definition: def,
			Edits: &Edits{IncludeWhenRenaming: ptr(true)}}
		if _, err := d.Bun.NewInsert().Model(&in).Exec(ctx); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var out Format
		if err := d.Bun.NewSelect().Model(&out).Where("id = ?", in.ID).Scan(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := out.Definition.ArrJSON(tc.app)
		if err != nil {
			t.Fatal(err)
		}
		sameJSON(t, got, []byte(tc.json))
		if out.App != tc.app || out.Origin != Dictionarry || out.GuideID != tc.name || !out.Edited() || !*out.Edits.IncludeWhenRenaming || out.CreatedAt.IsZero() {
			t.Errorf("%s: came back as %+v", tc.name, out)
		}
	}
	mine := Format{ID: db.NewID(), App: Sonarr, Origin: User, Definition: Definition{Name: "Mine", Conditions: []Condition{title("a", "a")}}}
	if _, err := d.Bun.NewInsert().Model(&mine).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var out Format
	if err := d.Bun.NewSelect().Model(&out).Where("id = ?", mine.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if out.Edits != nil || !reflect.DeepEqual(out.Definition, mine.Definition) {
		t.Errorf("came back as %+v", out)
	}
}

func TestFormatTableRefuses(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	insert := func(change func(*Format)) error {
		f := guideFormat()
		change(&f)
		_, err := d.Bun.NewInsert().Model(&f).Exec(ctx)
		return err
	}
	if err := insert(func(*Format) {}); err != nil {
		t.Fatal(err)
	}
	if err := insert(func(f *Format) { f.App = Sonarr }); err != nil {
		t.Errorf("the same guide ID for the other app: %v", err)
	}
	if err := insert(func(f *Format) { f.Origin = Dictionarry }); err != nil {
		t.Errorf("the same ID in the other guide: %v", err)
	}
	for name, change := range map[string]func(*Format){
		"the same guide format twice": func(*Format) {},
		"unknown app":                 func(f *Format) { f.App, f.GuideID = "x", "1" },
		"unknown origin":              func(f *Format) { f.Origin, f.GuideID = "x", "2" },
		"guide format without its ID": func(f *Format) { f.GuideID = "" },
		"user format with a guide ID": func(f *Format) { f.Origin = User },
		"user format with edits":      func(f *Format) { f.Origin, f.GuideID, f.Edits = User, "", &Edits{Name: ptr("x")} },
		"no name":                     func(f *Format) { f.GuideID, f.Definition.Name = "3", "" },
	} {
		if insert(change) == nil {
			t.Errorf("%s was stored", name)
		}
	}
}
