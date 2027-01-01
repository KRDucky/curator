package decision

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// files compares the release with the files it would replace. It has to
// improve on each of them, and hold everything they do.
func (e *Engine) files(in Input, r reading, covered []library.Episode, d Decision, score profile.ScoreResult) ([]FileTrace, Check, Check, error) {
	var traces []FileTrace
	var ups, cuts []Check
	for _, f := range in.Files {
		// A file for other episodes stays, whatever happens here.
		if in.Title.Kind == metadata.Series && !slices.ContainsFunc(covered, func(ep library.Episode) bool { return slices.Contains(f.Episodes, ep.ID) }) {
			continue
		}
		if f.Gone != "" {
			traces = append(traces, FileTrace{ID: f.ID, Path: f.Path, Ignored: "It doesn't count: " + f.Gone})
			continue
		}
		v, vs, err := e.value(f, in, r, score)
		if err != nil {
			return nil, Check{}, Check{}, err
		}
		traces = append(traces, v)
		up, cut := e.compare(r.quality, d, score, v, vs)
		if up.Outcome != Failed {
			if more := in.Title.refs(slices.DeleteFunc(slices.Clone(f.Episodes), func(id uuid.UUID) bool {
				return slices.ContainsFunc(covered, func(ep library.Episode) bool { return ep.ID == id })
			})); len(more) > 0 {
				up = Check{Outcome: Failed, Reason: fmt.Sprintf("The file here also has %s, which this release doesn't", codes(more))}
			}
		}
		if len(covered) > 1 || len(in.Files) > 1 && in.Title.Kind == metadata.Series {
			which := codes(in.Title.refs(f.Episodes)) + ": "
			up.Reason, cut.Reason = which+up.Reason, which+cut.Reason
		}
		ups, cuts = append(ups, up), append(cuts, cut)
	}
	none := "There's no file here to replace"
	if in.Title == nil {
		none = "Without a title there are no files to compare with"
	}
	up, cut := worst(ups, none), worst(cuts, none)
	up.Kind, cut.Kind = CheckUpgrade, CheckCutoff
	return traces, up, cut, nil
}

// worst is the check that decides for all of them; the first of its kind.
func worst(cs []Check, none string) Check {
	for _, o := range []CheckOutcome{Failed, Undecided, Passed, Skipped} {
		for _, c := range cs {
			if c.Outcome == o {
				return c
			}
		}
	}
	return Check{Outcome: Skipped, Reason: none}
}

// value works out what a file already here is worth against a release. Its
// formats count as they would for a release, penalties included, except that
// an AV1 file isn't valued lower for its codec: see keepAV1. A file made by
// local processing is worth what it was made from.
func (e *Engine) value(f File, in Input, r reading, release profile.ScoreResult) (FileTrace, profile.ScoreResult, error) {
	file, v, err := fileRelease(f, in)
	if err != nil {
		return v, profile.ScoreResult{}, err
	}
	s, err := e.score(file)
	if err != nil {
		return v, s, err
	}
	v.AcquisitionScore = s.Total
	total := span{score: s.Total}
	total.low, total.high = bounds(s)
	if f.isAV1(in) {
		if s, total, err = e.keepAV1(file, in.Title, s, release, codecOf(r.release, in.Title), &v); err != nil {
			return v, s, err
		}
	}
	v.ScoreLow, v.Score, v.ScoreHigh = total.low, total.score, total.high
	for _, x := range s.Formats {
		if x.Outcome != customformat.NotMet {
			v.Formats = append(v.Formats, x)
		}
	}
	return v, s, nil
}

// fileRelease is a file as a release, for formats to match.
func fileRelease(f File, in Input) (customformat.Release, FileTrace, error) {
	v := FileTrace{ID: f.ID, Path: f.Path, Size: f.Size, ValuedAs: f.Release, Probe: f.Probe, Processed: f.Processed}
	key, size := f.Quality, f.Size
	if f.Processed != nil {
		v.ValuedAs, key, size = f.Processed.Release, f.Processed.Quality, 0
		v.Notes = append(v.Notes, fmt.Sprintf("%s made this file, so it counts as what it was made from", f.Processed.By))
	}
	if v.ValuedAs == "" {
		v.ValuedAs = strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
	}
	q := quality.Unknown()
	if key != "" {
		var ok bool
		if q, ok = quality.ByKey(key); !ok {
			return customformat.Release{}, v, fmt.Errorf("file %s has the unknown quality %q", f.ID, key)
		}
	}
	if f.Processed == nil && f.Probe != nil {
		if real := probed(q, *f.Probe); real != q {
			v.Notes = append(v.Notes, fmt.Sprintf("Recorded as %s, but the video is %d×%d, so it counts as %s", q.Name(), f.Probe.Width, f.Probe.Height, real.Name()))
			q = real
		}
	}
	v.Quality = q.Key
	// Formats go by the same quality as the comparison does, and by the codec
	// the video has, whatever the name says. What a processed file was made
	// from had its own codec.
	codec := ""
	if f.Processed == nil && f.Probe != nil {
		codec = f.Probe.Codec
	}
	file, renamed := seen(readName(v.ValuedAs, size, nil, nil, in).release, in.Title, q, codec)
	if renamed {
		v.Notes = append(v.Notes, fmt.Sprintf("The name gives another codec, but the video is %s, so it counts as that", codec))
	}
	return file, v, nil
}

// probed corrects a quality's resolution by the video itself.
func probed(q quality.Quality, p Probe) quality.Quality {
	res := 0
	if p.Height > p.Width { // filmed upright
		p.Width, p.Height = p.Height, p.Width
	}
	switch {
	case p.Width <= 0 || p.Height <= 0:
		return q
	case p.Width > 1920 || p.Height > 1080:
		res = 2160
	case p.Width > 1280 || p.Height > 720:
		res = 1080
	case p.Width > 1024 || p.Height > 576:
		res = 720
	case q.Resolution < 720:
		return q // DVD, SDTV and the like
	default:
		res = 480
	}
	if q.Key == quality.KeyUnknown || q.Resolution == res {
		return q
	}
	for _, o := range quality.All() {
		if o.Source == q.Source && o.Modifier == q.Modifier && o.Resolution == res {
			return o
		}
	}
	return q
}

// compare judges the release against one file, by Sonarr's and Radarr's rules:
// a better quality is an upgrade until the file has the "upgrade until"
// quality; at the same quality, a better score is, until the file has the
// "upgrade until" score.
func (e *Engine) compare(q quality.Quality, d Decision, score profile.ScoreResult, f FileTrace, fs profile.ScoreResult) (up, cut Check) {
	fq, _ := quality.ByKey(f.Quality)
	mine, _, ok := e.rank(q.Key)
	theirs, item, known := e.rank(f.Quality)
	if !ok {
		return Check{Outcome: Skipped, Reason: "Not compared: the release's quality isn't in this profile"},
			Check{Outcome: Skipped, Reason: "Not compared: the release's quality isn't in this profile"}
	}
	if !known {
		why := fmt.Sprintf("The file here is %s, which isn't in this profile, so Curator can't tell which quality is better", fq.Name())
		if f.Quality == quality.KeyUnknown {
			why = "Curator doesn't know the quality of the file here"
		}
		return Check{Outcome: Undecided, Reason: why}, Check{Outcome: Skipped, Reason: why}
	}
	until := slices.IndexFunc(e.settings.Qualities, func(it profile.QualityItem) bool { return it.Name == e.settings.UpgradeUntil })
	switch {
	case mine > theirs:
		return Check{Outcome: Failed, Reason: fmt.Sprintf("%s is lower than the %s here", q.Name(), fq.Name())},
			Check{Outcome: Skipped, Reason: "It's no upgrade, so the upgrade limits don't matter"}
	case !e.settings.UpgradesAllowed:
		return Check{Outcome: Failed, Reason: "There's a file already, and upgrades are turned off in this profile"},
			Check{Outcome: Skipped, Reason: "Upgrades are turned off in this profile"}
	case mine < theirs:
		up = Check{Outcome: Passed, Reason: fmt.Sprintf("%s is better than the %s here", q.Name(), fq.Name())}
		if until >= 0 && theirs <= until {
			return up, Check{Outcome: Failed, Reason: fmt.Sprintf("The file here is %s, and quality upgrades stop at %s", fq.Name(), itemName(e.settings.Qualities[until]))}
		}
		return up, Check{Outcome: Passed, Reason: fmt.Sprintf("The file here is %s, below the %s that upgrades stop at", itemName(item), itemName(e.settings.Qualities[max(until, 0)]))}
	}

	gain := max(e.settings.MinUpgradeScore, 1)
	better := func(mine, theirs int) bool { return mine > theirs && mine-theirs >= gain }
	unsure := undecidedText(score, fs)
	switch worstCase, bestCase := better(d.ScoreLow, f.ScoreHigh), better(d.ScoreHigh, f.ScoreLow); {
	case worstCase != bestCase:
		up = Check{Outcome: Undecided, Reason: fmt.Sprintf("Curator can't tell about %s, and whether the score improves enough depends on it", unsure)}
	case bestCase:
		up = Check{Outcome: Passed, Reason: fmt.Sprintf("%d is higher than the %d of the file here", d.Score, f.Score)}
	case d.Score <= f.Score:
		up = Check{Outcome: Failed, Reason: fmt.Sprintf("%d is not higher than %d, the score of the file here", d.Score, f.Score)}
	default:
		up = Check{Outcome: Failed, Reason: fmt.Sprintf("%d is %d higher than the file here, and an upgrade takes at least %d", d.Score, d.Score-f.Score, gain)}
	}
	if f.Score != f.AcquisitionScore {
		up.Reason += fmt.Sprintf(". The file is AV1, and codec preferences aren't a reason to replace it: as a new release it would score %d", f.AcquisitionScore)
	}
	stop := e.settings.UpgradeUntilScore
	switch {
	case f.ScoreLow >= stop:
		cut = Check{Outcome: Failed, Reason: fmt.Sprintf("The file here has %d, and score upgrades stop at %d", f.Score, stop)}
	case f.ScoreHigh >= stop:
		cut = Check{Outcome: Undecided, Reason: fmt.Sprintf("Curator can't tell about %s, and whether the file here has the %d that upgrades stop at depends on it", undecidedText(fs), stop)}
	default:
		cut = Check{Outcome: Passed, Reason: fmt.Sprintf("The file here has %d, below the %d that upgrades stop at", f.Score, stop)}
	}
	return up, cut
}
