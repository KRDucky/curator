package decision

import (
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// Against says what a release was compared with.
type Against string

const (
	AgainstTitle Against = "title"
	// AgainstLibrary means only a library's rules were tested. Whatever the
	// verdict, nothing says which title the release is.
	AgainstLibrary Against = "library"
)

// Decision is a verdict with everything behind it. It stands alone: later
// changes to the title, the profile or the formats don't change what it says.
type Decision struct {
	Result
	At      time.Time        `json:"at"`
	Against Against          `json:"against"`
	Library metadata.Library `json:"library"`
	TitleID uuid.UUID        `json:"title_id"` // zero for AgainstLibrary
	Title   string           `json:"title,omitempty"`

	Release  ReleaseTrace  `json:"release"`
	Identity IdentityTrace `json:"identity"`
	Coverage *Coverage     `json:"coverage,omitempty"` // series only
	Want     []uuid.UUID   `json:"want,omitempty"`     // the episodes looked for
	Files    []FileTrace   `json:"files,omitempty"`
	Profile  ProfileTrace  `json:"profile"`
	// Overlaps are the profile's overlaps that kept a format from counting.
	Overlaps []OverlapTrace `json:"overlaps,omitempty"`
	// ScoreLow and ScoreHigh are the lowest and highest the score can be,
	// given the formats Curator couldn't decide on. Equal to Score without.
	ScoreLow  int `json:"score_low"`
	ScoreHigh int `json:"score_high"`
	// SizeSet names the size limits used; "" for none.
	SizeSet string `json:"size_set,omitempty"`
	// WaitUntil is when a Waiting release may be grabbed.
	WaitUntil *time.Time `json:"wait_until,omitempty"`
	// Notes say what Curator didn't have to go by.
	Notes []string `json:"notes,omitempty"`
	// Overridden is set on an Override.
	Overridden *Overridden `json:"overridden,omitempty"`
}

// ReleaseTrace is the release and how its name was read.
type ReleaseTrace struct {
	Name      string           `json:"name"`
	Size      int64            `json:"size,omitempty"`
	Protocol  profile.Protocol `json:"protocol,omitempty"`
	Indexer   string           `json:"indexer,omitempty"`
	Published *time.Time       `json:"published,omitempty"`
	Hash      string           `json:"hash,omitempty"`
	// Flags and Stated are what the indexer says; Stated are language Keys.
	Flags  []customformat.Flag `json:"flags,omitempty"`
	Stated []string            `json:"stated,omitempty"`

	// Unread says why the name couldn't be read; the rest is then empty.
	Unread    string   `json:"unread,omitempty"`
	Titles    []string `json:"titles,omitempty"`
	Year      int      `json:"year,omitempty"`
	Numbers   string   `json:"numbers,omitempty"` // "S01E02", "S01", "28"
	Quality   string   `json:"quality"`           // quality.Quality Key
	Version   int      `json:"version,omitempty"`
	Languages []string `json:"languages,omitempty"` // language.Language Keys
	Group     string   `json:"group,omitempty"`
	Edition   string   `json:"edition,omitempty"`
}

// NameKind says which of a title's names a release goes by.
type NameKind string

const (
	NameMain    NameKind = "main"    // the name shown in the library
	NameEnglish NameKind = "english" // the provider's English name
	NameRomaji  NameKind = "romaji"
	NameNative  NameKind = "native" // in the original language
	NameAlias   NameKind = "alias"
)

// IdentityTrace is what says that a release is the title.
type IdentityTrace struct {
	Name     string   `json:"name,omitempty"` // the title's name that matched
	NameKind NameKind `json:"name_kind,omitempty"`
	// Verified means a provider ID tagged in the name confirms the title. One
	// that only the indexer gives doesn't: it may be the ID it was asked for.
	Verified bool      `json:"verified,omitempty"`
	IDs      []IDTrace `json:"ids,omitempty"`
}

// IDFinding is what a provider ID says about the title.
type IDFinding string

const (
	IDMatches   IDFinding = "matches"
	IDConflicts IDFinding = "conflicts"
	IDUnknown   IDFinding = "unknown" // Curator can't tell whose it is
)

// IDTrace is one provider ID the release states.
type IDTrace struct {
	Provider metadata.Provider `json:"provider"`
	Value    string            `json:"value"`
	From     string            `json:"from"` // "name" or "indexer"
	Finding  IDFinding         `json:"finding"`
	Reason   string            `json:"reason"`
}

// EpisodeRef names an episode in a trace.
type EpisodeRef struct {
	ID   uuid.UUID `json:"id"`
	Code string    `json:"code"` // "S01E02"
	Name string    `json:"name,omitempty"`
}

// Coverage is which episodes a release holds.
type Coverage struct {
	How      string       `json:"how,omitempty"`
	Pack     bool         `json:"pack,omitempty"`
	Episodes []EpisodeRef `json:"episodes,omitempty"`
	// Missing were looked for, and the release doesn't have them.
	Missing []EpisodeRef `json:"missing,omitempty"`
	// Unlisted are numbers in the name that the provider doesn't list.
	Unlisted []string     `json:"unlisted,omitempty"`
	Unaired  []EpisodeRef `json:"unaired,omitempty"`
}

// FileTrace is how a file already there was valued.
type FileTrace struct {
	ID   uuid.UUID `json:"id"`
	Path string    `json:"path"`
	Size int64     `json:"size,omitempty"`
	// Ignored says why the file played no part.
	Ignored string `json:"ignored,omitempty"`
	// ValuedAs is the release name its formats were matched on, with Quality
	// and the codec Probe has in place of the name's own.
	ValuedAs string `json:"valued_as,omitempty"`
	Quality  string `json:"quality,omitempty"`
	// Score is what a release has to beat. ScoreLow and ScoreHigh are the
	// least and most it can be, whichever way undecided formats would go.
	Score     int `json:"score"`
	ScoreLow  int `json:"score_low"`
	ScoreHigh int `json:"score_high"`
	// AcquisitionScore is what the file would score as a new release. It
	// differs from Score for AV1 files: see Engine.keepAV1.
	AcquisitionScore int `json:"acquisition_score"`
	// CodecCredit is the part of Score for codec bonuses the release gets and
	// an AV1 file can't. Score is this and the counted Formats.
	CodecCredit int        `json:"codec_credit,omitempty"`
	Probe       *Probe     `json:"probe,omitempty"`
	Processed   *Processed `json:"processed,omitempty"`
	// Notes explain the value, as a penalty that isn't held against it.
	Notes []string `json:"notes,omitempty"`
	// Formats are those that matched or are undecided.
	Formats []FormatScore `json:"formats,omitempty"`
}

// ProfileTrace is the profile as it was.
type ProfileTrace struct {
	ID         uuid.UUID          `json:"id"`
	Name       string             `json:"name"`
	Revision   int64              `json:"revision,omitempty"`
	AssignedBy profile.AssignedBy `json:"assigned_by,omitempty"`
	Settings   profile.Settings   `json:"settings"` // in use, with the user's edits
	Delay      profile.Delay      `json:"delay"`
}

// OverlapTrace is an overlap that mattered to the score.
type OverlapTrace struct {
	profile.Overlap
	Names []string `json:"names"` // of Formats, in its order
	// LeftOut are the names of formats that matched, or may have, and don't
	// count.
	LeftOut []string `json:"left_out,omitempty"`
}

// Overridden is the user's choice to grab a release despite its verdict.
type Overridden struct {
	Reason  string      `json:"reason"`
	At      time.Time   `json:"at"`
	Verdict Verdict     `json:"verdict"` // the engine's own
	Why     string      `json:"why"`     // and its reason
	Checks  []CheckKind `json:"checks"`  // the ones set aside
}
