package nfo

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func intp(n int) *int { return &n }

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".nfo")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustParse(t *testing.T, b []byte) Document {
	t.Helper()
	d, err := Parse(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mustEncode(t *testing.T, d Document, detail Detail) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, d, detail); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReadFixtures(t *testing.T) {
	show := mustParse(t, fixture(t, "show")).Records[0]
	if show.Kind != Show || show.Title != "星の図書館 & Friends" || show.Year != 2024 ||
		len(show.Genres) != 2 || len(show.Ratings) != 1 || show.Ratings[0].Value != "8.2" ||
		len(show.Notes) != 0 {
		t.Fatalf("show = %+v", show)
	}
	want := []ProviderID{
		{"tvdb", "12345", true, "uniqueid"},
		{"tvdb", "12345", false, "tvdbid"},
		{"tmdb", "98765", false, "uniqueid"},
		{"imdb", "tt12345678", false, "imdbid"},
		{"anidb", "42", false, "uniqueid"},
		{"anilist", "123", false, "uniqueid"},
		{"anilist", "456", false, "uniqueid"},
	}
	if !reflect.DeepEqual(show.IDs, want) {
		t.Fatalf("IDs = %+v", show.IDs)
	}
	movie := mustParse(t, fixture(t, "movie")).Records[0]
	if movie.Kind != Movie || movie.IDs[0].Value != "tt0123456" || movie.Runtime != 102 {
		t.Fatalf("movie = %+v", movie)
	}
	eps := mustParse(t, fixture(t, "multi")).Records
	if len(eps) != 2 || *eps[0].Season != 0 || *eps[1].Episode != 2 || *eps[1].Absolute != 2 ||
		eps[0].IDs[0].Value == eps[1].IDs[0].Value {
		t.Fatalf("episodes = %+v", eps)
	}
	season := mustParse(t, []byte("<season><season>0</season><title>Specials</title></season>")).Records[0]
	if season.Kind != Season || season.Season == nil || *season.Season != 0 {
		t.Fatalf("season = %+v", season)
	}
}

func TestURLReferences(t *testing.T) {
	for _, c := range []struct {
		url, provider, id string
		kind              Kind
	}{
		{"https://www.imdb.com/title/tt12345678/", "imdb", "tt12345678", Unknown},
		{"https://www.themoviedb.org/movie/123-title", "tmdb", "123", Movie},
		{"https://www.themoviedb.org/tv/00042-title", "tmdb", "42", Show},
		{"https://thetvdb.com/dereferrer/series/123", "tvdb", "123", Show},
		{"http://thetvdb.com/?tab=series&id=123", "tvdb", "123", Show},
		{"https://anidb.net/anime/42", "anidb", "42", Unknown},
		{"https://anilist.co/anime/123/title", "anilist", "123", Unknown},
		{"https://myanimelist.net/anime/123/title", "mal", "123", Unknown},
	} {
		t.Run(c.provider+c.id+string(c.kind), func(t *testing.T) {
			d := mustParse(t, []byte(c.url+"\n"))
			r := d.Records[0]
			if !d.URLOnly || r.Kind != c.kind || r.IDs[0] != (ProviderID{c.provider, c.id, false, "url"}) {
				t.Fatalf("document = %+v", d)
			}
		})
	}
	for _, s := range []string{
		"https://imdb.com.example.invalid/title/tt1234567",
		"https://imdb.com@evil.invalid/title/tt1234567",
		"https://thetvdb.com/series/star-library",
		"https://imdb.com/title/tt1234567\nScene release notes",
		"Release group: fictional\nhttps://imdb.com/title/tt1234567",
	} {
		if _, err := Parse(strings.NewReader(s)); !errors.Is(err, ErrNotMetadata) {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestParseBounds(t *testing.T) {
	for _, c := range []struct {
		raw string
		err error
	}{
		{"<foo/>", ErrNotMetadata},
		{"<!DOCTYPE movie [<!ENTITY x SYSTEM \"file:///etc/passwd\">]><movie><title>&x;</title></movie>", ErrInvalid},
		{"<movie><title>x</movie>", ErrInvalid},
		{"<movie/> <movie/>", ErrInvalid},
		{"<movie>" + strings.Repeat("<x>", MaxDepth) + strings.Repeat("</x>", MaxDepth) + "</movie>", ErrTooLarge},
		{strings.Repeat("x", MaxBytes+1), ErrTooLarge},
		{strings.Repeat("<episodedetails/>", MaxRecords+1), ErrTooLarge},
		{"<movie>" + strings.Repeat("<x/>", MaxTokens/2) + "</movie>", ErrTooLarge},
		{"<movie>\xff</movie>", ErrInvalid},
	} {
		if _, err := Parse(strings.NewReader(c.raw)); !errors.Is(err, c.err) {
			t.Errorf("len %d: got %v want %v", len(c.raw), err, c.err)
		}
	}
	d := mustParse(t, []byte("\xef\xbb\xbf<movie><imdbid>bad</imdbid><tmdbid>0</tmdbid><id>123</id><year>-1</year><uniqueid type=\"unknown\">2</uniqueid></movie>"))
	if len(d.Records[0].Notes) != 3 || len(d.Records[0].IDs) != 0 {
		t.Fatalf("invalid IDs: %+v", d)
	}
}

func TestEncode(t *testing.T) {
	d := mustParse(t, fixture(t, "show"))
	b := mustEncode(t, d, Full)
	if !bytes.Contains(b, []byte("星の図書館 &amp; Friends")) ||
		bytes.Count(b, []byte("<tvdbid>")) != 1 ||
		bytes.Contains(b, []byte("<anilistid>")) || bytes.Contains(b, []byte("<playcount>")) ||
		!canonicalGenerated(b) {
		t.Fatalf("unexpected output:\n%s", b)
	}
	ids := mustEncode(t, d, IdentificationOnly)
	if bytes.Contains(ids, []byte("<plot>")) || !bytes.Contains(ids, []byte("<uniqueid")) || !canonicalGenerated(ids) {
		t.Fatalf("identity-only output:\n%s", ids)
	}
	eps := mustParse(t, fixture(t, "multi"))
	if b := mustEncode(t, eps, Full); !canonicalGenerated(b) || len(mustParse(t, b).Records) != 2 {
		t.Fatalf("multi-episode output:\n%s", b)
	}
	eps.Records[1].Episode = intp(1)
	if err := Encode(&bytes.Buffer{}, eps, Full); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate slots: %v", err)
	}
}

func TestMergeMissing(t *testing.T) {
	before := fixture(t, "show")
	desired := Document{Records: []Record{{Kind: Show, Title: "Different title", Plot: "New plot",
		IDs:  []ProviderID{{Provider: "tvdb", Value: "12345"}, {Provider: "mal", Value: "99", Default: true}},
		Tags: []string{"new"}, Runtime: 24}}}
	after, err := MergeMissing(before, desired, Full)
	if err != nil {
		t.Fatal(err)
	}
	close := bytes.Index(before, []byte("</tvshow>"))
	if !bytes.HasPrefix(after, before[:close]) || !bytes.HasSuffix(after, before[close:]) ||
		bytes.Contains(after, []byte("New plot")) || bytes.Contains(after, []byte("Different title")) ||
		!bytes.Contains(after, []byte("<malid>99</malid>")) ||
		bytes.Contains(after, []byte("type=\"mal\" default=\"true\"")) {
		t.Fatalf("unsafe merge:\n%s", after)
	}
	again, err := MergeMissing(after, desired, Full)
	if err != nil || !bytes.Equal(after, again) {
		t.Fatalf("non-idempotent merge: %v", err)
	}
	desired.Records[0].IDs[0].Value = "444"
	if _, err := MergeMissing(before, desired, Full); !errors.Is(err, ErrConflict) {
		t.Fatalf("ID conflict: %v", err)
	}
	if _, err := MergeMissing([]byte("<tvshow><lockdata>true</lockdata></tvshow>"), desired, Full); !errors.Is(err, ErrProtected) {
		t.Fatalf("locked: %v", err)
	}
	eps := mustParse(t, fixture(t, "multi"))
	eps.Records[1].Episode = intp(3)
	if _, err := MergeMissing(fixture(t, "multi"), eps, Full); !errors.Is(err, ErrConflict) {
		t.Fatalf("episode mismatch: %v", err)
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct {
		k    Kind
		name string
		want []string
	}{
		{Movie, "Title.2024.mkv", []string{"Title.2024.nfo", "movie.nfo"}},
		{Movie, "movie.mkv", []string{"movie.nfo"}},
		{Show, "", []string{"tvshow.nfo"}},
		{Season, "", []string{"season.nfo"}},
		{Episode, "Title - S00E01.mkv", []string{"Title - S00E01.nfo"}},
	} {
		got, err := Names(c.k, c.name)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%v %v", got, err)
		}
	}
	if _, err := Names(Movie, "../x.mkv"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestConflictingEvidence(t *testing.T) {
	d := mustParse(t, []byte("<movie><tmdbid>1</tmdbid><uniqueid type=\"tmdb\">2</uniqueid></movie>"))
	if len(d.Records[0].IDs) != 2 || len(d.Records[0].Notes) != 1 {
		t.Fatalf("conflict lost: %+v", d)
	}
	if err := Encode(&bytes.Buffer{}, d, Full); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict exported: %v", err)
	}
	r := mustParse(t, []byte("<episodedetails><episode>1</episode><episode>2</episode></episodedetails>")).Records[0]
	if len(r.Notes) != 1 || *r.Episode != 1 {
		t.Fatalf("numbering conflict: %+v", r)
	}
}
