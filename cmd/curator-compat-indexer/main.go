// curator-compat-indexer is a development-only Newznab fixture server.
// Run only inside an isolated disposable Arr container. It never serves NZBs.
package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const caps = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="1.0" title="Curator isolated fixture" />
  <limits max="100" default="100" />
  <searching>
    <search available="yes" supportedParams="q" />
    <tv-search available="yes" supportedParams="q,tvdbid,imdbid,tmdbid,season,ep" />
    <movie-search available="yes" supportedParams="q,imdbid,tmdbid" />
  </searching>
  <categories>
    <category id="2000" name="Movies"><subcat id="2040" name="HD"/></category>
    <category id="5000" name="TV"><subcat id="5040" name="HD"/></category>
  </categories>
</caps>`

type feed struct {
	App       string    `json:"app"`
	GUID      string    `json:"guid"`
	Release   string    `json:"release"`
	Size      int64     `json:"size"`
	Published time.Time `json:"published"`
	TVDB      string    `json:"tvdb,omitempty"`
	TMDB      string    `json:"tmdb,omitempty"`
	IMDb      string    `json:"imdb,omitempty"`
	Languages []string  `json:"languages,omitempty"`
	Scene     bool      `json:"scene,omitempty"`
}

type attr struct {
	XMLName xml.Name `xml:"newznab:attr"`
	Name    string   `xml:"name,attr"`
	Value   string   `xml:"value,attr"`
}

type rss struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	NS      string   `xml:"xmlns:newznab,attr"`
	Channel channel  `xml:"channel"`
}

type channel struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	Description string   `xml:"description"`
	Response    response `xml:"newznab:response"`
	Items       []item   `xml:"item"`
}

type response struct {
	Offset int `xml:"offset,attr"`
	Total  int `xml:"total,attr"`
}

type enclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type item struct {
	Title       string    `xml:"title"`
	GUID        string    `xml:"guid"`
	Link        string    `xml:"link"`
	Category    string    `xml:"category"`
	Published   string    `xml:"pubDate"`
	Description string    `xml:"description"`
	Size        int64     `xml:"size"`
	Enclosure   enclosure `xml:"enclosure"`
	Attrs       []attr    `xml:"newznab:attr"`
}

func readFeed(path string) (*feed, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var v feed
	dec := json.NewDecoder(io.LimitReader(f, 65536))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("extra fixture content")
	}
	if v.GUID == "" || v.Release == "" || v.Size <= 0 || v.Published.IsZero() || (v.App != "sonarr" && v.App != "radarr") {
		return nil, fmt.Errorf("invalid fixture feed")
	}
	return &v, nil
}

func makeItem(v *feed, base string) item {
	// This URL is deliberately not a usable download.
	link := base + "/never-download/" + url.PathEscape(v.GUID)
	cat, catID := "TV > HD", "5040"
	if v.App == "radarr" {
		cat, catID = "Movies > HD", "2040"
	}
	i := item{Title: v.Release, GUID: v.GUID, Link: link, Category: cat, Published: v.Published.UTC().Format(time.RFC1123Z),
		Description: "Synthetic fixture; no media", Size: v.Size, Enclosure: enclosure{link, v.Size, "application/x-nzb"}}
	add := func(name, value string) {
		if value != "" {
			i.Attrs = append(i.Attrs, attr{Name: name, Value: value})
		}
	}
	add("category", catID)
	add("size", fmt.Sprint(v.Size))
	add("tvdbid", v.TVDB)
	add("tmdbid", v.TMDB)
	add("imdb", strings.TrimPrefix(v.IMDb, "tt"))
	add("usenetdate", i.Published)
	for _, l := range v.Languages {
		add("language", l)
	}
	if v.Scene {
		add("prematch", "1")
	}
	return i
}

func handler(path, base string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "fixture is read-only", http.StatusMethodNotAllowed)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/never-download/") {
			log.Print("REFUSED: attempted fixture download")
			http.Error(w, "no media exists", http.StatusGone)
			return
		}
		if r.URL.Path != "/api" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		switch r.URL.Query().Get("t") {
		case "caps":
			_, _ = io.WriteString(w, caps)
		case "search", "tvsearch", "movie":
			v, err := readFeed(path)
			if err != nil {
				log.Printf("invalid fixture feed: %v", err)
				http.Error(w, "invalid fixture", http.StatusInternalServerError)
				return
			}
			result := rss{Version: "2.0", NS: "http://www.newznab.com/DTD/2010/feeds/attributes/",
				Channel: channel{Title: "Curator fixture", Link: base, Description: "No real releases or downloads"}}
			// A single active fixture permits deliberate wrong-name / ID cases
			// even when the app searches by the target's identifier.
			offset := r.URL.Query().Get("offset")
			n, err := strconv.Atoi(offset)
			if offset != "" && (err != nil || n < 0) {
				http.Error(w, "invalid offset", http.StatusBadRequest)
				return
			}
			if v != nil {
				result.Channel.Response.Total = 1
				result.Channel.Response.Offset = n
			}
			if v != nil && n == 0 {
				log.Printf("served fixture %s type=%s", v.GUID, r.URL.Query().Get("t"))
				result.Channel.Items = []item{makeItem(v, base)}
				result.Channel.Response.Total = 1
			}
			_, _ = io.WriteString(w, xml.Header)
			if err := xml.NewEncoder(w).Encode(result); err != nil {
				log.Printf("write XML: %v", err)
			}
		default:
			http.Error(w, "unsupported fixture query", http.StatusBadRequest)
		}
	})
}

func main() {
	path := flag.String("feed", "", "path to the active synthetic feed JSON")
	flag.Parse()
	if *path == "" {
		log.Fatal("-feed is required")
	}
	// Fixed loopback only; never a public or host-facing bind.
	const addr = "127.0.0.1:18080"
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		log.Fatal(err)
	}
	s := &http.Server{Handler: handler(*path, "http://"+addr), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second}
	log.Fatal(s.Serve(l))
}
