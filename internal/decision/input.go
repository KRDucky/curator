package decision

import (
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/profile"
)

// Rules are the user's settings that releases are judged by.
type Rules struct {
	Profile profile.Profile
	// AssignedBy says whether the profile is the title's own or its library's.
	AssignedBy profile.AssignedBy
	// Formats must hold every format the profile scores. Others are matched
	// and shown too, without a score.
	Formats  []customformat.Format
	FixesOff customformat.FixesOff
	// Sizes are the size limits per quality. A quality without one has none.
	Sizes guide.QualitySizes
	// Blocked are the releases Curator never grabs.
	Blocked []Blocked
	// Anime links the IDs of anime providers to series; nil when the lists
	// haven't been downloaded.
	Anime *animelists.Index
}

// BlockedBy says who put a release on the "Never grab" list.
type BlockedBy string

const (
	BlockedByUser    BlockedBy = "user"
	BlockedByFailure BlockedBy = "failure" // an earlier download of it failed
)

// Blocked is a release Curator never grabs. It is recognised by its hash or
// its name.
type Blocked struct {
	Name    string
	Hash    string    // torrent info hash; "" for none
	TitleID uuid.UUID // only for this title; zero for all
	By      BlockedBy
	Reason  string
}

// Release is what an indexer offers, or a pasted name.
type Release struct {
	Name string
	// Size is in bytes; 0 is unknown.
	Size     int64
	Protocol profile.Protocol // "" is unknown
	// Published is when it was posted; zero is unknown.
	Published time.Time
	Indexer   string
	Hash      string // torrent info hash; "" for none
	Flags     []customformat.Flag
	// Languages the indexer states. None: the name's count.
	Languages []language.Language
	// IDs the indexer states for the release, besides those in its name.
	IDs []metadata.ID
}

// Title is the library title a release is compared with.
type Title struct {
	library.Title
	// Info is the provider's description: names, original language, running
	// time. Without a stored copy only the title's own name and year are set.
	Info metadata.Title
	// IDs are the title's verified provider IDs. Removed are those the user
	// took off it.
	IDs, Removed []metadata.ID
	// Episodes are all of a series' episodes.
	Episodes []library.Episode
	// Films are the movies that specials of the series are linked to.
	Films []library.LinkedFilm
	// Owners are other titles Curator knows by an ID the release states.
	Owners []Owner
	// Others are the library's titles, to notice another of the same name.
	Others []library.Title
}

// Owner is the title an ID belongs to.
type Owner struct {
	ID   metadata.ID
	Name string
}

// Processed says a file was made from a release by local processing, such as
// FileFlows encoding it to AV1.
type Processed struct {
	By string `json:"by"` // "FileFlows"
	// Release and Quality are those of the file it was made from.
	Release string `json:"release"`
	Quality string `json:"quality"` // quality.Quality Key
}

// Probe is what ffprobe says about a file's video.
type Probe struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Codec  string `json:"codec"` // "av1", "hevc"
}

// File is a file the title already has.
type File struct {
	ID        uuid.UUID
	Path      string
	Release   string // the release it was imported from; "" goes by Path
	Size      int64
	Quality   string // quality.Quality Key recorded at import; "" is unknown
	Episodes  []uuid.UUID
	Probe     *Probe     // nil when it hasn't been probed
	Processed *Processed // nil when it wasn't, or Curator doesn't know
	// Gone says why the file doesn't count ("missing since …"); "" when it's
	// there.
	Gone string
}

// Input is one release to decide on.
type Input struct {
	Release Release
	Library metadata.Library
	// Title is nil to test a release against a library's rules alone. Then
	// nothing says the release is the right title, and the decision says so.
	Title *Title
	// Want are the episodes looked for. None: any the release holds.
	Want  []uuid.UUID
	Files []File
	// Notes say what the caller couldn't find, for the trace.
	Notes []string
	// Now is the time the decision is made for.
	Now time.Time
}
