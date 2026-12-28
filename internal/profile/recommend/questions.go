package recommend

import (
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
)

// Questions returns the wizard's ordered, stable question catalogue. Unanswered
// questions intentionally retain the guide's (or the existing profile's) values.
func Questions() []Question {
	anime := []metadata.Library{metadata.LibraryAnime, metadata.LibraryAnimeMovies}
	choice := func(id, text, help string) Choice { return Choice{ID: id, Text: text, Help: help} }
	qs := []Question{
		{ID: "resolution", Text: "What is the highest resolution you want?", Choices: []Choice{
			choice("1080p", "Full HD (1080p)", "Allows lower resolutions according to the guide."),
			choice("2160p", "4K (2160p)", "Your screen and player should handle 4K."),
			choice("720p", "720p", "A smaller resolution ceiling."),
		}},
		{ID: "source", Text: "What quality and file size do you prefer?", Help: "Source and resolution affect typical sizes; the accepted guide's size limits still apply.", Choices: []Choice{
			choice("web", "WEB downloads and rips", "Exclude Blu-ray sources."),
			choice("bluray", "Blu-ray encodes and WEB", "Exclude remuxes and full discs."),
			choice("remux", "Remux, Blu-ray encodes and WEB", "Allow larger lossless disc copies, not full discs."),
		}},
		{ID: "hdr", Text: "What dynamic range can your screens play?", Choices: []Choice{
			choice("sdr", "Prefer SDR", "Avoid named HDR and Dolby Vision releases."),
			choice("hdr10", "Prefer HDR", "Avoid Dolby Vision that the guide identifies as lacking HDR fallback."),
			choice("dv-fallback", "Prefer Dolby Vision with HDR fallback", "Reject Dolby Vision without fallback when identified by the guide; HDR and SDR remain alternatives."),
		}},
		{ID: "audio", Text: "What audio is worth preferring?", Choices: []Choice{
			choice("atmos", "Atmos / object audio", "Prefer formats identified as Atmos or DTS:X."),
			choice("lossless", "Lossless audio", "Prefer TrueHD, DTS-HD MA and FLAC."),
			choice("standard", "Prefer standard audio", "Deprioritize the named premium audio formats, not other release attributes."),
		}},
		{ID: "language", Text: "Which spoken language do you want?", Choices: []Choice{
			choice("original", "Original language", "Based on the title's metadata and release language."),
			choice("english", "English audio", ""),
			choice("any", "Any language", ""),
		}},
		{ID: "anime-audio", Text: "How do you watch anime?", Libraries: anime, Choices: []Choice{
			choice("dual", "Prefer dual audio", "Prefer releases tagged as dual audio."),
			choice("subbed", "Prefer original audio with subtitles", "Deprioritize known dubbed-only and raw releases; subtitles cannot be verified from names alone."),
			choice("dubbed", "Prefer dubbed audio", "Prefer named dubs and dual audio. The TRaSH anime templates block dubbed-only releases."),
		}},
		{ID: "anime-source", Text: "Do you prefer fan-subtitled releases?", Libraries: anime, Choices: []Choice{
			choice("fansub", "Prefer tagged fansubs", ""),
			choice("official", "Prefer releases not tagged as fansubs", "A missing tag is not proof of official subtitles."),
		}},
		{ID: "codec", Text: "Which video codecs do you prefer for new downloads?", Help: "These are release-name preferences, not a guarantee of direct play.", Choices: []Choice{
			choice("avoid-av1", "Reject incoming AV1, keep existing AV1", "The decision engine protects existing AV1 files from codec-only replacements."),
			choice("hevc", "Prefer HEVC / x265 encode tags", "The selected guide may have additional codec and quality restrictions."),
			choice("h264", "Prefer H.264 / x264 encode tags", "The selected guide may have additional codec and quality restrictions."),
		}},
		{ID: "upgrades", Text: "Should Curator keep looking for upgrades?", Choices: []Choice{
			choice("off", "Keep the first acceptable file", ""),
			choice("best", "Upgrade quality and custom-format score", "Continue toward the best allowed quality and a higher score."),
		}},
	}
	for i := range qs {
		for j := range qs[i].Choices {
			c := &qs[i].Choices[j]
			if qs[i].ID == "anime-source" || qs[i].ID == "anime-audio" && c.ID == "subbed" ||
				qs[i].ID == "codec" && (c.ID == "hevc" || c.ID == "h264") {
				c.UnavailableIn = []customformat.Origin{customformat.Dictionarry}
			}
			if qs[i].ID == "anime-audio" && c.ID == "dubbed" {
				c.UnavailableIn = []customformat.Origin{customformat.TRaSH}
			}
		}
	}
	return qs
}

func (p Preferences) answer(id string) string {
	if a := p.Answers[id]; len(a) != 0 {
		return a[0]
	}
	return ""
}
