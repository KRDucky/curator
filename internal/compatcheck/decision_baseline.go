package compatcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/metadata"
)

type DecisionCapture struct {
	Kind       string                      `json:"kind"`
	PlanSHA256 string                      `json:"plan_sha256"`
	CapturedAt time.Time                   `json:"captured_at"`
	Apps       map[customformat.App]AppRun `json:"apps"`
	Results    map[string]SearchResult     `json:"results"`
}

type SearchResult struct {
	Mode      string             `json:"mode"`
	Returned  *bool              `json:"returned"`
	Served    bool               `json:"served"`
	Decision  *SearchDecision    `json:"decision"`
	Blocklist *BlocklistEvidence `json:"blocklist"`
}

type BlocklistEvidence struct {
	SourceTitle     string    `json:"source_title"`
	TitleID         int       `json:"title_id"`
	Indexer         string    `json:"indexer"`
	Protocol        string    `json:"protocol"`
	SeededPublished time.Time `json:"seeded_published"`
	APIVerified     bool      `json:"api_verified"`
}

type SearchDecision struct {
	PublishDate         time.Time       `json:"publishDate"`
	Indexer             string          `json:"indexer"`
	Protocol            json.RawMessage `json:"protocol"`
	TVDB                json.RawMessage `json:"tvdbId"`
	TMDB                json.RawMessage `json:"tmdbId"`
	IMDb                json.RawMessage `json:"imdbId"`
	MappedSeriesID      int             `json:"mappedSeriesId"`
	MappedMovieID       int             `json:"mappedMovieId"`
	Approved            *bool           `json:"approved"`
	Rejected            *bool           `json:"rejected"`
	TemporarilyRejected *bool           `json:"temporarilyRejected"`
	DownloadAllowed     *bool           `json:"downloadAllowed"`
	Score               *int            `json:"customFormatScore"`
	Matches             []string        `json:"customFormats"`
	Rejections          json.RawMessage `json:"rejections"`
	Quality             json.RawMessage `json:"quality"`
	Size                *int64          `json:"size"`
	Languages           json.RawMessage `json:"languages"`
	IndexerFlags        json.RawMessage `json:"indexerFlags"`
}

// identityValue accommodates Arr's numeric IDs and string IMDb IDs.
func identityValue(raw json.RawMessage) string {
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimPrefix(str, "tt")
	}
	return string(raw)
}

func validateOffer(c DecisionCase, r SearchResult) error {
	if len(c.IndexerIDs) == 0 && c.BlockedBy != decision.BlockedByFailure {
		return nil
	}
	if r.Decision == nil {
		return fmt.Errorf("missing identity/blocklist offer evidence for %s", c.ID)
	}
	u := r.Decision
	for _, id := range c.IndexerIDs {
		var actual json.RawMessage
		switch id.Provider {
		case metadata.TVDB:
			actual = u.TVDB
		case metadata.TMDB:
			actual = u.TMDB
		case metadata.IMDb:
			actual = u.IMDb
		default:
			return fmt.Errorf("unsupported oracle provider %s", id.Provider)
		}
		if len(actual) == 0 || identityValue(actual) != strings.TrimPrefix(id.Value, "tt") {
			return fmt.Errorf("unverified offered provider ID %s for %s", id.Provider, c.ID)
		}
	}
	if c.BlockedBy == decision.BlockedByFailure {
		b := r.Blocklist
		mapped := u.MappedMovieID
		if c.App == customformat.Sonarr {
			mapped = u.MappedSeriesID
		}
		if b == nil || !b.APIVerified || b.SourceTitle != c.Release ||
			b.TitleID <= 0 || mapped != b.TitleID || b.Indexer != "Curator Fixture" ||
			b.Indexer != u.Indexer || b.Protocol != "usenet" ||
			(identityValue(u.Protocol) != "usenet" && identityValue(u.Protocol) != "1") ||
			b.SeededPublished.IsZero() || !b.SeededPublished.Equal(u.PublishDate) {
			return fmt.Errorf("unverified failed-release blocklist evidence for %s", c.ID)
		}
	}
	return nil
}

// DecisionPlanDigest uses the byte-for-byte CLI plan encoding that the real
// capture script hashes, including the final newline.
func DecisionPlanDigest(m DecisionMatrix) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return "", err
	}
	return digest(b.Bytes()), nil
}

func (b DecisionCapture) Validate(m DecisionMatrix, pins map[customformat.App]AppRun) error {
	d, err := DecisionPlanDigest(m)
	if err != nil {
		return err
	}
	if b.Kind != "decision-capture" || b.PlanSHA256 != d || b.CapturedAt.IsZero() {
		return fmt.Errorf("not a complete current decision oracle")
	}
	if len(pins) != 2 || !reflect.DeepEqual(b.Apps, pins) {
		return fmt.Errorf("decision capture does not match the parser oracle's exact app versions/images")
	}
	n := 0
	for _, c := range m.Cases {
		if c.Mode == "curator-only" {
			continue
		}
		n++
		r, ok := b.Results[c.ID]
		if !ok || r.Mode != c.Mode || !r.Served || r.Returned == nil {
			return fmt.Errorf("missing or invalid served search evidence for %s", c.ID)
		}
		if err := validateOffer(c, r); err != nil {
			return err
		}
		if !*r.Returned {
			if r.Decision != nil {
				return fmt.Errorf("filtered release has a decision: %s", c.ID)
			}
			continue
		}
		u := r.Decision
		if u == nil || u.Approved == nil || u.Rejected == nil || u.TemporarilyRejected == nil ||
			u.DownloadAllowed == nil || u.Score == nil || u.Matches == nil || u.Size == nil || *u.Size != c.Size ||
			len(u.Rejections) == 0 || len(u.Quality) == 0 || len(u.Languages) == 0 || len(u.IndexerFlags) == 0 {
			return fmt.Errorf("incomplete real decision resource for %s", c.ID)
		}
		if *u.Approved && (*u.Rejected || *u.TemporarilyRejected) || !*u.Approved && !*u.Rejected && !*u.TemporarilyRejected {
			return fmt.Errorf("inconsistent real verdict flags for %s", c.ID)
		}
		seen := map[string]bool{}
		for _, id := range u.Matches {
			f, ok := m.Formats[id]
			if !ok || f.App != c.App || seen[id] {
				return fmt.Errorf("unknown/wrong-app/duplicate real format %s for %s", id, c.ID)
			}
			seen[id] = true
		}
	}
	if len(b.Results) != n {
		return fmt.Errorf("oracle has %d results, want exactly %d", len(b.Results), n)
	}
	return nil
}

func CompareDecisions(m DecisionMatrix, b DecisionCapture, pins map[customformat.App]AppRun) ([]Difference, error) {
	if err := b.Validate(m, pins); err != nil {
		return nil, err
	}
	diffs := []Difference{}
	for _, c := range m.Cases {
		got, err := m.Evaluate(c)
		if err != nil {
			return nil, err
		}
		if got.Verdict != c.Want {
			return nil, fmt.Errorf("curator policy regression: %s: %s, want %s", c.ID, got.Verdict, c.Want)
		}
		if c.Mode == "curator-only" {
			continue
		}
		r := b.Results[c.ID]
		difference := func(field, u, g string) {
			if u != g {
				diffs = append(diffs, Difference{Case: c.ID, Field: field, Upstream: u, Curator: g})
			}
		}
		// A filtered feed is not a returned negative verdict. Review explicitly
		// even where Curator also refuses it; never count those as parity.
		if !*r.Returned {
			difference("verdict", "not-returned", string(got.Verdict))
			continue
		}
		u := r.Decision
		// Arr represents both "not needed" and hard disallows as rejected;
		// their raw rejection text remains in the oracle.
		status := "rejected"
		if *u.Approved {
			status = "approved"
		} else if *u.TemporarilyRejected && !*u.Rejected {
			status = "waiting"
		}
		curator := "rejected"
		if got.Verdict == decision.Grabbed {
			curator = "approved"
		} else if got.Verdict == decision.Waiting {
			curator = "waiting"
		}
		difference("verdict", status, curator)
		difference("release-score", fmt.Sprint(*u.Score), fmt.Sprint(got.Score))
		// The Arr fixture database has both guides loaded, but only this case's
		// selected source is scored. Compare every selected rule, not irrelevant
		// zero-score definitions from the other profile.
		for _, k := range []string{"av1", "hevc", "h264", "group", "scene"} {
			if _, ok := c.Scores[k]; !ok {
				continue
			}
			id := decisionKey(c.App, c.Guide, k)
			f := m.Formats[id].Format
			a := customformat.NotMet
			if slices.Contains(u.Matches, id) {
				a = customformat.Met
			}
			g := customformat.NotMet
			for _, result := range got.Formats {
				if result.FormatID == f.ID {
					g = result.Outcome
					break
				}
			}
			difference(id, string(a), string(g))
		}
	}
	return diffs, nil
}
