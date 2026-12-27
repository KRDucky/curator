package dictionarry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
)

func TestNumericOperations(t *testing.T) {
	total := 0
	f := fstest.MapFS{"ops/10.last.sql": {Data: []byte("SELECT 10;")}, "ops/2.first.sql": {Data: []byte("SELECT 2;")}}
	ops, e := operations(f, "ops", false, &total)
	if e != nil || len(ops) != 2 || ops[0].order != 2 || ops[1].order != 10 {
		t.Fatalf("%+v %v", ops, e)
	}
	f["ops/02.duplicate.sql"] = &fstest.MapFile{Data: []byte("SELECT 2;")}
	if _, e = operations(f, "ops", false, &total); e == nil {
		t.Fatal("duplicate numeric prefix accepted")
	}
	f = fstest.MapFS{"ops/1.link.sql": {Mode: os.ModeSymlink, Data: []byte("/etc/passwd")}}
	if _, e = operations(f, "ops", false, &total); e == nil {
		t.Fatal("link accepted")
	}
}
func TestReplayIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, c, _, p, e := openReplay(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	defer c.Close()
	p.schema = true
	if _, e = c.ExecContext(ctx, "CREATE TABLE sample(id INTEGER PRIMARY KEY, name TEXT)"); e != nil {
		t.Fatal(e)
	}
	p.schema = false
	file := filepath.Join(t.TempDir(), "forbidden.db")
	for _, q := range []string{"ATTACH '" + file + "' AS disk", "VACUUM INTO '" + file + "'", "PRAGMA writable_schema=ON", "PRAGMA temp_store=FILE", "SELECT load_extension('bad')", "SELECT readfile('/etc/passwd')", "CREATE VIRTUAL TABLE x USING fts5(content)", "CREATE TEMP TABLE t(x)", "CREATE TABLE another(x)", "WITH RECURSIVE t(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM t) SELECT * FROM t"} {
		if _, e = c.ExecContext(ctx, q); e == nil {
			t.Errorf("unsafe query succeeded: %s", q)
		}
	}
	if _, e = os.Stat(file); !os.IsNotExist(e) {
		t.Fatalf("unexpected file %v", e)
	}
	if _, e = c.ExecContext(ctx, "INSERT INTO sample VALUES(1,'safe'); UPDATE sample SET name='ok' WHERE id=1"); e != nil {
		t.Fatal(e)
	}
	var got string
	if e = c.QueryRowContext(ctx, "SELECT name FROM sample").Scan(&got); e != nil || got != "ok" {
		t.Fatalf("got %q: %v", got, e)
	}
}
func TestReplayRenameHistory(t *testing.T) {
	ctx := context.Background()
	db, c, h, p, e := openReplay(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	defer c.Close()
	p.schema = true
	if _, e = c.ExecContext(ctx, "CREATE TABLE custom_formats(id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT UNIQUE NOT NULL)"); e != nil {
		t.Fatal(e)
	}
	p.schema = false
	exec := func(s string) {
		t.Helper()
		if _, e := c.ExecContext(ctx, s); e != nil {
			t.Fatal(e)
		}
		if h.err != nil {
			t.Fatal(h.err)
		}
	}
	exec("INSERT INTO custom_formats(name) VALUES('A'); UPDATE custom_formats SET name='B' WHERE name='A'; UPDATE custom_formats SET name='C' WHERE name='B'")
	if got := strings.Join(h.former("custom_formats", 1, "C"), ","); got != "A,B" {
		t.Fatalf("lineage %q", got)
	}
	exec("INSERT INTO custom_formats(name) VALUES('A'); DELETE FROM custom_formats WHERE name='A'")
	if got := strings.Join(h.former("custom_formats", 1, "C"), ","); got != "B" {
		t.Fatalf("reused alias %q", got)
	}
	exec("DELETE FROM custom_formats WHERE name='C'; INSERT INTO custom_formats(id,name) VALUES(1,'New')")
	if got := h.former("custom_formats", 1, "New"); len(got) != 0 {
		t.Fatalf("delete/create inherited %v", got)
	}
}
func TestPinnedSchemaSmoke(t *testing.T) {
	root := os.Getenv("CURATOR_DICTIONARRY_SCHEMA")
	if root == "" {
		t.Skip("set CURATOR_DICTIONARRY_SCHEMA to schema 1.1.0 checkout")
	}
	// This deliberately small operation history tests the real schema, not a
	// second implementation of the schema that might mask compatibility bugs.
	data := fstest.MapFS{"ops/2.rename.sql": {Data: []byte("UPDATE custom_formats SET name='New' WHERE name='Old';")}, "ops/1.create.sql": {Data: []byte(`
 INSERT INTO regular_expressions(name,pattern) VALUES('Example','Example');
 INSERT INTO custom_formats(name,description,include_in_rename) VALUES('Old','desc',1),('Movie Only','',0);
 INSERT INTO custom_format_conditions(custom_format_name,name,type,arr_type,negate,required) VALUES('Old','Example','release_title','all',0,1),('Movie Only','Example','release_title','radarr',0,1);
 INSERT INTO condition_patterns VALUES('Old','Example','Example'),('Movie Only','Example','Example');
 INSERT INTO quality_profiles(name) VALUES('Profile');
 INSERT INTO quality_profile_qualities(quality_profile_name,quality_name,position,enabled,upgrade_until) VALUES('Profile','WEBDL-1080p',0,1,1);
 INSERT INTO quality_profile_custom_formats VALUES('Profile','Old','all',10),('Profile','Old','radarr',20),('Profile','Movie Only','radarr',30);
 INSERT INTO radarr_quality_definitions(name,quality_name,min_size,max_size,preferred_size) VALUES('Sizes','WEBDL-1080p',1,10,5);
 `)}}
	s, e := Read(os.DirFS(root), data, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	if len(s.Formats) != 3 || len(s.Profiles) != 2 || len(s.QualitySizes) != 1 || len(s.Problems) != 1 {
		t.Fatalf("formats=%d profiles=%d sizes=%d problems=%+v", len(s.Formats), len(s.Profiles), len(s.QualitySizes), s.Problems)
	}
	for _, f := range s.Formats {
		if f.GuideID == "New" && (len(f.RenamedFrom) != 1 || f.RenamedFrom[0] != "Old") {
			t.Fatalf("lost old name %+v", f)
		}
	}
	for _, p := range s.Profiles {
		want := 10
		if p.App == customformat.Radarr {
			want = 20
		}
		if p.Scores["New"] != want {
			t.Fatalf("scores %+v", p.Scores)
		}
	}
}
func TestPinnedDictionarry(t *testing.T) {
	schema, db := os.Getenv("CURATOR_DICTIONARRY_SCHEMA"), os.Getenv("CURATOR_DICTIONARRY_DATABASE")
	if schema == "" || db == "" {
		t.Skip("set pinned schema and database paths")
	}
	s, e := Read(os.DirFS(schema), os.DirFS(db), "7f8638a")
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("formats=%d profiles=%d sizes=%d problems=%d", len(s.Formats), len(s.Profiles), len(s.QualitySizes), len(s.Problems))
	for _, p := range s.Problems {
		t.Logf("%s %s %s: %s", p.App, p.Kind, p.Item, p.Reason)
	}
	if len(s.Formats) < 400 || len(s.Profiles) < 20 {
		t.Fatalf("unexpectedly incomplete guide")
	}
}

func TestReplayTimeout(t *testing.T) {
	ctx := context.Background()
	db, c, _, p, e := openReplay(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	defer c.Close()
	p.schema = true
	if _, e = c.ExecContext(ctx, "CREATE TABLE numbers(n INTEGER)"); e != nil {
		t.Fatal(e)
	}
	p.schema = false
	if _, e = c.ExecContext(ctx, "INSERT INTO numbers VALUES "+strings.TrimSuffix(strings.Repeat("(1),", 1000), ",")); e != nil {
		t.Fatal(e)
	}
	limited, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	var n int64
	e = c.QueryRowContext(limited, "SELECT sum(a.n+b.n+c.n+d.n) FROM numbers a CROSS JOIN numbers b CROSS JOIN numbers c CROSS JOIN numbers d").Scan(&n)
	if e == nil || limited.Err() == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("unbounded query: elapsed %v error %v", time.Since(start), e)
	}
}
func TestReadRejectsWholeHostileReplay(t *testing.T) {
	schema := fstest.MapFS{"ops/0.schema.sql": {Data: []byte("CREATE TABLE sample(name TEXT);")}}
	database := fstest.MapFS{"ops/1.attack.sql": {Data: []byte("INSERT INTO sample VALUES('safe'); ATTACH ':memory:' AS forbidden;")}}
	s, e := Read(schema, database, "bad")
	if e == nil || s.Revision != "" || !strings.Contains(e.Error(), "1.attack.sql") {
		t.Fatalf("returned partial or unexplained snapshot: %+v %v", s, e)
	}
}
