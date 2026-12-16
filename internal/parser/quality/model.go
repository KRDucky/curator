// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Qualities/Revision.cs, QualityModel.cs and
// QualityDetectionSource.cs. Copyright the Sonarr contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// the same files (QualityModel adds ModifierDetectionSource).
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: value types; QualityModel's weight-based comparison is
// left to the decision engine (it depends on quality definitions).

package quality

import "fmt"

// DetectionSource says where a part of the quality came from.
type DetectionSource int

// Detection sources, in upstream order.
const (
	DetectedUnknown DetectionSource = iota
	DetectedName
	DetectedExtension
	DetectedMediaInfo
)

var detectionNames = [...]string{"unknown", "name", "extension", "mediainfo"}

// String returns the lower-case name ("name", "extension").
func (d DetectionSource) String() string {
	if d < 0 || int(d) >= len(detectionNames) {
		return "unknown"
	}
	return detectionNames[d]
}

// Revision is a release's version: proper/repack bumps Version, each REAL
// tag counts in Real.
type Revision struct {
	Version  int
	Real     int
	IsRepack bool
}

// NewRevision returns the default revision (version 1).
func NewRevision() Revision { return Revision{Version: 1} }

// Equal compares Version and Real, as upstream does (IsRepack is ignored).
func (r Revision) Equal(o Revision) bool { return r.Version == o.Version && r.Real == o.Real }

// Compare orders by Real, then Version: -1, 0 or 1.
func (r Revision) Compare(o Revision) int {
	switch {
	case r.Real > o.Real:
		return 1
	case r.Real < o.Real:
		return -1
	case r.Version > o.Version:
		return 1
	case r.Version < o.Version:
		return -1
	}
	return 0
}

// String formats like upstream: "v2", "v2 Real:1".
func (r Revision) String() string {
	if r.Real > 0 {
		return fmt.Sprintf("v%d Real:%d", r.Version, r.Real)
	}
	return fmt.Sprintf("v%d", r.Version)
}

// Model is a parsed quality (upstream QualityModel).
type Model struct {
	Quality  Quality
	Revision Revision

	SourceDetectionSource     DetectionSource
	ResolutionDetectionSource DetectionSource
	RevisionDetectionSource   DetectionSource
	// ModifierDetectionSource is set by ParseMovie only (Radarr).
	ModifierDetectionSource DetectionSource
}

func newModel() Model {
	return Model{Quality: Unknown(), Revision: NewRevision()}
}

// String formats like upstream: "WEBDL-1080p v1".
func (m Model) String() string {
	return m.Quality.Name() + " " + m.Revision.String()
}
