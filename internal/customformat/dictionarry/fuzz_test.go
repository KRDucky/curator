package dictionarry

import (
	"archive/zip"
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
)

// Use the same actual pinned PCD schema as the replay test. Each mutated SQL
// operation runs in a new bounded, isolated in-memory database.
func FuzzDictionarryGuideOperations(f *testing.F) {
	schema, err := zip.OpenReader("../../../testdata/compat/guides/schema.zip")
	if err != nil {
		f.Fatal(err)
	}
	defer schema.Close()
	const base = `
INSERT INTO regular_expressions(name,pattern) VALUES('Example','Example');
INSERT INTO custom_formats(name,description,include_in_rename) VALUES('Old','desc',1);
INSERT INTO custom_format_conditions(custom_format_name,name,type,arr_type,negate,required) VALUES('Old','Example','release_title','all',0,1);
INSERT INTO condition_patterns VALUES('Old','Example','Example');
INSERT INTO quality_profiles(name) VALUES('Profile');
INSERT INTO quality_profile_qualities(quality_profile_name,quality_name,position,enabled,upgrade_until) VALUES('Profile','WEBDL-1080p',0,1,1);
INSERT INTO quality_profile_custom_formats VALUES('Profile','Old','all',10);
`
	valid, err := Read(&schema.Reader, fstest.MapFS{"ops/1.base.sql": {Data: []byte(base)}}, "fuzz")
	if err != nil || len(valid.Formats) != 2 || len(valid.Profiles) != 2 {
		f.Fatalf("valid seed failed to produce both app templates: %v", err)
	}
	f.Add(true, base)
	f.Add(false, "UPDATE custom_formats SET name='New' WHERE name='Old';")
	f.Add(false, "UPDATE regular_expressions SET pattern='[';")
	f.Add(false, "DELETE FROM custom_formats WHERE name='Old';")
	f.Add(false, "ATTACH ':memory:' AS forbidden;")
	f.Fuzz(func(t *testing.T, replaceBase bool, sql string) {
		if len(sql) > 64<<10 {
			t.Skip("bounded fuzz operation")
		}
		files := fstest.MapFS{"ops/1.base.sql": {Data: []byte(base)}}
		if replaceBase {
			files["ops/1.base.sql"].Data = []byte(sql)
		} else {
			files["ops/2.mutation.sql"] = &fstest.MapFile{Data: []byte(sql)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s, err := ReadContext(ctx, &schema.Reader, files, "fuzz")
		if err != nil {
			if s.Revision != "" {
				t.Fatal("failed replay returned a partial revision")
			}
			return
		}
		if s.Guide != customformat.Dictionarry || s.Revision != "fuzz" {
			t.Fatal("incorrect snapshot provenance")
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("accepted invalid snapshot: %v", err)
		}
	})
}
