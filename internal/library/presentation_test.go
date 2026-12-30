package library

import (
	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
	"testing"
)

func TestLocalPresentationRequiresMatchingAndNoConflictingIDs(t *testing.T) {
	known := []metadata.ID{{Provider: metadata.TMDB, Value: "12"}}
	match := nfo.ProviderID{Provider: "tmdb", Value: "12"}
	unknown := nfo.ProviderID{Provider: "trakt", Value: "88"}
	conflict := nfo.ProviderID{Provider: "tmdb", Value: "13"}
	if !matchesLocal([]nfo.ProviderID{unknown, match}, known) || matchesLocal([]nfo.ProviderID{unknown}, known) || matchesLocal([]nfo.ProviderID{match, conflict}, known) || matchesLocal(nil, known) {
		t.Fatal("local evidence was misclassified")
	}
}
