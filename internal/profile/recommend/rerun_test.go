package recommend

import (
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/google/uuid"
)

func rerunInput(t *testing.T, in Input, p Preferences) Input {
	t.Helper()
	current := preview(t, p, in).Profile
	current.ID, current.Revision = uuid.New(), 1
	in.Current = &current
	return in
}

func requireConflict(t *testing.T, p Preferences, in Input, want string) Recommendation {
	t.Helper()
	if in.Current == nil {
		d := draftForTests(t, p, in)
		in.Draft = &d
	}
	r, err := Preview(p, in)
	if err != nil || !slices.ContainsFunc(r.Conflicts, func(c Conflict) bool { return strings.Contains(c.Text, want) }) {
		t.Fatalf("expected conflict mentioning %q: %+v, %v", want, r.Conflicts, err)
	}
	return r
}

func rerunResolution(t *testing.T, in Input) {
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web"))
	r := preview(t, args(metadata.LibraryMovies, "resolution", "2160p"), in)
	file := decision.File{ID: uuid.New(), Path: "Dune.2021.1080p.AMZN.WEB-DL.DDP5.1.H.264-FLUX.mkv", Release: "Dune.2021.1080p.AMZN.WEB-DL.DDP5.1.H.264-FLUX", Quality: "webdl-1080p", Size: 2 << 30}
	d := verdictFor(t, engineFor(t, r), titleFor(metadata.LibraryMovies, "Dune", 2021, "en"), "Dune.2021.2160p.AMZN.WEB-DL.HDR10.DDP5.1.H.265-FLUX", file)
	requireVerdict(t, d, decision.Grabbed, decision.CheckUpgrade, decision.Passed)
}
func TestRecommendationRerunHigherResolutionUpgradesExistingFile(t *testing.T) {
	rerunResolution(t, fixtureInput())
}

func rerunSource(t *testing.T, in Input) {
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web"))
	r := preview(t, args(metadata.LibraryMovies, "source", "remux"), in)
	file := decision.File{ID: uuid.New(), Path: "Dune.2021.1080p.AMZN.WEB-DL.DDP5.1.H.264-FLUX.mkv", Release: "Dune.2021.1080p.AMZN.WEB-DL.DDP5.1.H.264-FLUX", Quality: "webdl-1080p", Size: 2 << 30}
	d := verdictFor(t, engineFor(t, r), titleFor(metadata.LibraryMovies, "Dune", 2021, "en"), "Dune.2021.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-FraMeSToR", file)
	requireVerdict(t, d, decision.Grabbed, decision.CheckUpgrade, decision.Passed)
}
func TestRecommendationRerunBetterSourceUpgradesExistingFile(t *testing.T) {
	rerunSource(t, fixtureInput())
}

func rerunTemplateConflict(t *testing.T, in Input) {
	in.DefaultGuide = customformat.Dictionarry
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web"))
	requireConflict(t, args(metadata.LibraryMovies, "resolution", "2160p"), in, "different Dictionarry template")
	requireConflict(t, args(metadata.LibraryMovies, "source", "remux"), in, "different Dictionarry template")
}
func TestRecommendationRerunNeedingAnotherTemplateIsAConflict(t *testing.T) {
	rerunTemplateConflict(t, fixtureInput())
}

func rerunHDR(t *testing.T, in Input) {
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "2160p", "source", "web", "hdr", "sdr"))
	r := preview(t, args(metadata.LibraryMovies, "hdr", "hdr10"), in)
	e, title := engineFor(t, r), titleFor(metadata.LibraryMovies, "Dune", 2021, "en")
	prefix := "Dune.2021.2160p.AMZN.WEB-DL."
	sdr := verdictFor(t, e, title, prefix+"SDR.DDP5.1.H.265-FLUX")
	hdr := verdictFor(t, e, title, prefix+"HDR10.DDP5.1.H.265-FLUX")
	plus := verdictFor(t, e, title, prefix+"HDR10Plus.DDP5.1.H.265-FLUX")
	if hdr.Score <= sdr.Score || plus.Score <= sdr.Score {
		t.Fatalf("HDR preference not reflected: HDR %d HDR10+ %d SDR %d", hdr.Score, plus.Score, sdr.Score)
	}
	for _, f := range r.Formats {
		if f.GuideID == roles["sdr"].radarr || f.GuideID == roles["sdr"].dictionarry {
			if r.Profile.ScoreOf(f.ID).WizardQuestion == "hdr" {
				t.Fatal("stale SDR score")
			}
		}
	}
}
func TestRecommendationRerunSDRToHDRPrefersHDR(t *testing.T) { rerunHDR(t, fixtureInput()) }

func rerunCodec(t *testing.T, in Input) {
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "2160p", "source", "web", "codec", "hevc"))
	r := preview(t, args(metadata.LibraryMovies, "codec", "h264"), in)
	for _, f := range r.Formats {
		if f.GuideID == roles["hevc"].radarr && r.Profile.ScoreOf(f.ID).WizardQuestion != "" {
			t.Fatal("old HEVC score retained")
		}
	}
	e, title := engineFor(t, r), titleFor(metadata.LibraryMovies, "Dune", 2021, "en")
	h264 := verdictFor(t, e, title, "Dune.2021.2160p.AMZN.WEB-DL.DDP5.1.H.264-FLUX")
	hevc := verdictFor(t, e, title, "Dune.2021.2160p.AMZN.WEB-DL.DDP5.1.H.265-FLUX")
	if h264.Score <= hevc.Score {
		t.Fatalf("H264 %d not preferred over HEVC %d", h264.Score, hevc.Score)
	}
}
func TestRecommendationRerunCodecChangeDropsTheOldPreference(t *testing.T) {
	rerunCodec(t, fixtureInput())
}

func TestRecommendationRerunKeepsScoresTheUserTyped(t *testing.T) {
	in := rerunInput(t, fixtureInput(), args(metadata.LibraryMovies, "resolution", "2160p", "hdr", "sdr"))
	for _, f := range in.Formats {
		if f.Origin == customformat.TRaSH && f.App == customformat.Radarr && f.GuideID == roles["sdr"].radarr {
			sc := in.Current.ScoreOf(f.ID)
			if sc.WizardQuestion != "hdr" {
				t.Fatal("missing provenance")
			}
			old := sc.Value()
			in.Current.SetScore(f.ID, number(old))
			r := requireConflict(t, args(metadata.LibraryMovies, "hdr", "hdr10"), in, "manual score")
			got := r.Profile.ScoreOf(f.ID)
			if got == nil || got.Value() != old || got.WizardQuestion != "" {
				t.Fatal("manual score was removed or claimed")
			}
			return
		}
	}
	t.Fatal("missing SDR role")
}

func blockedInput() Input {
	in := fixtureInput()
	s := &in.Accepted[0]
	id := "dc98083864ea246d05a42df0d05f81cc"
	s.Formats = append(s.Formats, guide.Format{App: customformat.Radarr, GuideID: id, Definition: customformat.Definition{Name: "x265 (HD)", Conditions: []customformat.Condition{{Name: "HD x265", Type: customformat.TypeReleaseTitle, Pattern: "1080p.*H.265"}}}})
	for i := range s.Profiles {
		if s.Profiles[i].App == customformat.Radarr {
			s.Profiles[i].Scores[id] = -10000
		}
	}
	in.Formats = append(stored(*s), stored(in.Accepted[1])...)
	return in
}
func TestRecommendationHEVCBlockedByTemplateIsAConflict(t *testing.T) {
	requireConflict(t, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web", "codec", "hevc"), blockedInput(), "blocks the HD HEVC")
}
func TestRecommendationHDRBlockedByTemplateIsAConflict(t *testing.T) {
	requireConflict(t, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web", "hdr", "hdr10"), blockedInput(), "blocks the HD HEVC")
}
func TestRecommendationEnglishWithDualAudioIsAConflict(t *testing.T) {
	requireConflict(t, args(metadata.LibraryAnime, "language", "english", "anime-audio", "dual"), fixtureInput(), "English-only")
}
func TestRecommendationEnglishWithDubbedIsAConflict(t *testing.T) {
	requireConflict(t, args(metadata.LibraryAnime, "language", "english", "anime-audio", "dubbed"), fixtureInput(), "English-only")
}
func TestRecommendationDictionarryUnavailableChoicesAdvertised(t *testing.T) {
	for _, q := range Questions() {
		for _, c := range q.Choices {
			want := q.ID == "anime-source" || q.ID == "anime-audio" && c.ID == "subbed" || q.ID == "codec" && (c.ID == "hevc" || c.ID == "h264")
			if slices.Contains(c.UnavailableIn, customformat.Dictionarry) != want {
				t.Fatalf("%s/%s", q.ID, c.ID)
			}
		}
	}
}
func TestRecommendationSplitGroupNameDescribesSurvivors(t *testing.T) {
	in := fixtureInput()
	p := args(metadata.LibraryMovies, "resolution", "1080p", "source", "bluray")
	d := draftForTests(t, p, in)
	d.Settings.Qualities = append([]profile.QualityItem{{Name: "Remux 1080p", Allowed: true, Qualities: []string{"remux-1080p", "bluray-1080p"}}}, slices.DeleteFunc(d.Settings.Qualities, func(q profile.QualityItem) bool { return q.Name == "remux-1080p" || q.Name == "bluray-1080p" })...)
	in.Draft = &d
	r := preview(t, p, in)
	if slices.ContainsFunc(r.Profile.Effective().Qualities, func(q profile.QualityItem) bool {
		return q.Allowed && strings.Contains(strings.ToLower(q.Name), "remux")
	}) {
		t.Fatal("misleading group name")
	}
}

func rerunLossless(t *testing.T, in Input) {
	in = rerunInput(t, in, args(metadata.LibraryMovies, "resolution", "2160p", "audio", "standard", "codec", "avoid-av1"))
	r := preview(t, args(metadata.LibraryMovies, "audio", "lossless"), in)
	for _, f := range r.Formats {
		s := r.Profile.ScoreOf(f.ID)
		if s.WizardQuestion == "audio" && s.Value() < 0 {
			t.Fatalf("stale premium audio penalty: %s %d", f.Effective().Name, s.Value())
		}
		if (f.GuideID == roles["av1"].radarr || f.GuideID == roles["av1"].dictionarry) && (s.WizardQuestion != "codec" || s.Value() >= 0) {
			t.Fatal("unanswered codec block lost")
		}
	}
	e, title := engineFor(t, r), titleFor(metadata.LibraryMovies, "Dune", 2021, "en")
	lossless := verdictFor(t, e, title, "Dune.2021.2160p.WEB-DL.TrueHD.HEVC-GRP")
	standard := verdictFor(t, e, title, "Dune.2021.2160p.WEB-DL.DDP5.1.HEVC-GRP")
	if lossless.Score <= standard.Score {
		t.Fatalf("lossless %d not above standard %d", lossless.Score, standard.Score)
	}
}

func TestRecommendationRerunStandardToLosslessDropsOldPenalties(t *testing.T) {
	rerunLossless(t, fixtureInput())
}
