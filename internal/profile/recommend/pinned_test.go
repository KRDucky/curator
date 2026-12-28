package recommend

import (
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/customformat/dictionarry"
	"github.com/KRDucky/curator/internal/customformat/trash"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
)

// Match the fixtures used by the M5.3/M5.4 importer tests. M5.8 vendors
// the pinned guides; for now the full-guide checks are opt-in and offline.
func TestRecommendationPinnedTRaSH(t *testing.T) {
	root := os.Getenv("CURATOR_TRASH_FIXTURE")
	if root == "" {
		t.Skip("set CURATOR_TRASH_FIXTURE to TRaSH b839273")
	}
	s, err := trash.Read(os.DirFS(root), "b839273")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Formats) != 477 || len(s.Profiles) != 62 {
		t.Fatalf("not the pinned guide: %d formats, %d profiles", len(s.Formats), len(s.Profiles))
	}
	pinned(t, s)
}

func TestRecommendationPinnedDictionarry(t *testing.T) {
	schema, database := os.Getenv("CURATOR_DICTIONARRY_SCHEMA"), os.Getenv("CURATOR_DICTIONARRY_DATABASE")
	if schema == "" || database == "" {
		t.Skip("set CURATOR_DICTIONARRY_SCHEMA and CURATOR_DICTIONARRY_DATABASE to the M5.4 pinned checkouts")
	}
	s, err := dictionarry.Read(os.DirFS(schema), os.DirFS(database), "7f8638a")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Formats) < 400 || len(s.Profiles) != 22 {
		t.Fatalf("not the pinned guide: %d formats, %d profiles", len(s.Formats), len(s.Profiles))
	}
	pinned(t, s)
}

func pinned(t *testing.T, s guide.Snapshot) {
	in := Input{DefaultGuide: s.Guide, Accepted: []guide.Snapshot{s}, Formats: stored(s)}
	t.Run("rerun-SDR-to-HDR", func(t *testing.T) { rerunHDR(t, in) })
	t.Run("rerun-standard-to-lossless", func(t *testing.T) { rerunLossless(t, in) })
	if s.Guide == customformat.TRaSH {
		t.Run("rerun-resolution-upgrade", func(t *testing.T) { rerunResolution(t, in) })
		t.Run("rerun-source-upgrade", func(t *testing.T) { rerunSource(t, in) })
		t.Run("rerun-codec-preference", func(t *testing.T) { rerunCodec(t, in) })
		t.Run("dubbed-only-unavailable", func(t *testing.T) {
			for _, lib := range []metadata.Library{metadata.LibraryAnime, metadata.LibraryAnimeMovies} {
				requireConflict(t, args(lib, "language", "any", "anime-audio", "dubbed"), in, "explicitly blocks")
			}
		})
		t.Run("blocked-HD-HEVC", func(t *testing.T) {
			requireConflict(t, args(metadata.LibraryMovies, "codec", "hevc"), in, "blocks the HD HEVC")
		})
	} else {
		t.Run("rerun-unanswered-source", func(t *testing.T) { rerunDictionarryUnansweredSource(t, in) })
		t.Run("rerun-template-conflict", func(t *testing.T) { rerunTemplateConflict(t, in) })
		t.Run("HD-Blu-ray-HDR-supported", func(t *testing.T) {
			r := preview(t, args(metadata.LibraryMovies, "resolution", "1080p", "source", "bluray", "hdr", "hdr10"), in)
			e := engineFor(t, r)
			requireVerdict(t, verdictFor(t, e, titleFor(metadata.LibraryMovies, "Dune", 2021, "en"), "Dune.2021.1080p.BluRay.HDR10.H.265.DTS-HD.MA-FraMeSToR"), decision.Grabbed, decision.CheckMinScore, decision.Passed)
		})
	}
	t.Run("blocked-HD-HDR", func(t *testing.T) {
		requireConflict(t, args(metadata.LibraryMovies, "resolution", "1080p", "source", "web", "hdr", "hdr10"), in, "blocks")
	})
	t.Run("English-dual-conflict", func(t *testing.T) {
		requireConflict(t, args(metadata.LibraryAnime, "language", "english", "anime-audio", "dual"), in, "English-only")
	})
	t.Run("English-dubbed-conflict", func(t *testing.T) {
		requireConflict(t, args(metadata.LibraryAnime, "language", "english", "anime-audio", "dubbed"), in, "English-only")
	})
	for _, lib := range metadata.Libraries {
		t.Run(string(lib), func(t *testing.T) {
			for _, src := range []string{"web", "bluray", "remux"} {
				for _, res := range []string{"1080p", "2160p"} {
					t.Run(res+"/"+src, func(t *testing.T) {
						p := args(lib, "resolution", res, "source", src, "upgrades", "best", "codec", "avoid-av1")
						if res == "2160p" {
							p.Answers["hdr"] = []string{"dv-fallback"}
						}
						if lib.Anime() {
							p.Answers["anime-audio"] = []string{"dual"}
						}
						r := preview(t, p, in)
						engineFor(t, r)
					})
				}
			}
		})
	}
	// A real TRaSH Sonarr release name from the corpus. The exact same tag
	// variants are also useful against the entire Dictionarry snapshot.
	t.Run("dual-audio-real-name", func(t *testing.T) {
		r := preview(t, args(metadata.LibraryAnime, "anime-audio", "dual", "codec", "avoid-av1"), in)
		e := engineFor(t, r)
		title := titleFor(metadata.LibraryAnime, "Frieren: Beyond Journey's End", 2023, "ja")
		name := "Frieren.Beyond.Journeys.End.S01E01.The.Journeys.End.1080p.CR.WEB-DL.DUAL.AAC2.0.H.264-VARYG"
		// Dictionarry recognizes full Dual Audio tags; test actual tags
		// separately from TRaSH's shorter DUAL convention.
		if s.Guide == customformat.Dictionarry {
			name = strings.Replace(name, ".DUAL.", ".Dual.Audio.", 1)
		}
		single := strings.ReplaceAll(strings.ReplaceAll(name, ".DUAL", ""), ".Dual.Audio", "")
		d, other := verdictFor(t, e, title, name), verdictFor(t, e, title, single)
		if d.Score <= other.Score {
			t.Fatalf("dual audio score %d <= %d", d.Score, other.Score)
		}
		requireVerdict(t, d, decision.Grabbed, decision.CheckMinScore, decision.Passed)
		requireVerdict(t, other, decision.Grabbed, decision.CheckMinScore, decision.Passed)
		av1 := strings.Replace(name, "H.264", "AV1", 1)
		requireVerdict(t, verdictFor(t, e, title, av1), decision.Rejected, decision.CheckMinScore, decision.Failed)
	})
	t.Run("av1-retention-real-guide", func(t *testing.T) {
		for _, lib := range []metadata.Library{metadata.LibraryTV, metadata.LibraryMovies} {
			t.Run(string(lib), func(t *testing.T) {
				r := preview(t, args(lib, "resolution", "1080p", "source", "web", "codec", "avoid-av1", "upgrades", "best"), in)
				e := engineFor(t, r)
				title := titleFor(lib, "Dune", 2021, "en")
				prefix := "Dune.2021."
				var episodes []uuid.UUID
				if lib.Kind() == metadata.Series {
					prefix += "S01E01."
					episodes = []uuid.UUID{title.Episodes[0].ID}
				}
				name := prefix + "1080p.AMZN.WEB-DL.DDP5.1."
				av1 := name + "AV1-FLUX"
				file := decision.File{ID: uuid.New(), Path: av1 + ".mkv", Release: av1, Quality: "webdl-1080p", Episodes: episodes, Size: 2 << 30}
				requireVerdict(t, verdictFor(t, e, title, av1), decision.Rejected, decision.CheckMinScore, decision.Failed)
				requireVerdict(t, verdictFor(t, e, title, name+"H.264-FLUX", file), decision.NotNeeded, decision.CheckUpgrade, decision.Failed)
				// Some WEB-1080p templates reject HEVC independently. At 4K
				// HEVC is acceptable: verify codec-only retention there too.
				r = preview(t, args(lib, "resolution", "2160p", "source", "web", "codec", "avoid-av1", "upgrades", "best"), in)
				e = engineFor(t, r)
				uhd := prefix + "2160p.AMZN.WEB-DL.HDR10.DDP5.1."
				requireVerdict(t, verdictFor(t, e, title, uhd+"HEVC-FLUX", file), decision.Grabbed, decision.CheckUpgrade, decision.Passed)
				file.Path, file.Release, file.Quality = uhd+"AV1-FLUX.mkv", uhd+"AV1-FLUX", "webdl-2160p"
				requireVerdict(t, verdictFor(t, e, title, uhd+"HEVC-FLUX", file), decision.NotNeeded, decision.CheckUpgrade, decision.Failed)
			})
		}
	})
	t.Run("dv-fallback-real-guide", func(t *testing.T) {
		for _, lib := range []metadata.Library{metadata.LibraryTV, metadata.LibraryMovies} {
			r := preview(t, args(lib, "resolution", "2160p", "source", "web", "hdr", "dv-fallback"), in)
			e := engineFor(t, r)
			title := titleFor(lib, "Dune", 2021, "en")
			name := "Dune.2021."
			if lib.Kind() == metadata.Series {
				name += "S01E01."
			}
			name += "2160p.AMZN.WEB-DL."
			hdr := verdictFor(t, e, title, name+"HDR10.DDP5.1.H.265-FLUX")
			dv := verdictFor(t, e, title, name+"DV.HDR10.DDP5.1.H.265-FLUX")
			bad := verdictFor(t, e, title, name+"DV.DDP5.1.H.265-FLUX")
			requireVerdict(t, bad, decision.Rejected, decision.CheckMinScore, decision.Failed)
			if dv.Score <= hdr.Score {
				t.Fatalf("%s: DV w/HDR score %d <= HDR score %d", lib, dv.Score, hdr.Score)
			}
			requireVerdict(t, dv, decision.Grabbed, decision.CheckMinScore, decision.Passed)
		}
	})
}
