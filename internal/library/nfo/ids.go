package nfo

import (
	"net/url"
	"strings"
)

// normalizeID accepts only the providers Curator knows about. Keep decimal
// strings as strings: a long ID must never be truncated by integer parsing.
func normalizeID(provider, value string) (ProviderID, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "myanimelist" {
		p = "mal"
	}
	v := strings.ToLower(strings.TrimSpace(value))
	switch p {
	case "imdb":
		v = strings.TrimPrefix(v, "tt")
		if !positiveDecimal(v) || len(v) > 62 {
			return ProviderID{}, false
		}
		v = strings.TrimLeft(v, "0")
		if len(v) < 7 {
			v = strings.Repeat("0", 7-len(v)) + v
		}
		v = "tt" + v
	case "tmdb", "tvdb", "anidb", "anilist", "mal", "kitsu", "tvmaze", "trakt":
		if !positiveDecimal(v) || len(v) > 64 {
			return ProviderID{}, false
		}
		v = strings.TrimLeft(v, "0")
	default:
		return ProviderID{}, false
	}
	return ProviderID{Provider: p, Value: v}, true
}

func positiveDecimal(v string) bool {
	if v == "" || strings.Trim(v, "0") == "" {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func knownProvider(p string) bool {
	switch strings.ToLower(p) {
	case "imdb", "tmdb", "tvdb", "anidb", "anilist", "mal", "myanimelist", "kitsu", "tvmaze", "trakt":
		return true
	}
	return false
}

// Only series may have several IDs from cour-based anime providers, matching
// the library's title identity rules. Each movie and individual record is
// otherwise single-valued per provider.
func multipleIDs(kind Kind, provider string) bool {
	if kind != Show {
		return false
	}
	switch provider {
	case "anilist", "anidb", "mal", "kitsu":
		return true
	}
	return false
}

// parseReference accepts a standalone URL from a known provider only, and
// never follows it. A slug-only link is not a provider ID. Anime provider
// URLs can describe films as well as series, so leave their kind unknown.
func parseReference(s string) (Document, bool) {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Port() != "" || strings.ContainsAny(s, "\r\n\t ") {
		return Document{}, false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	var provider, value string
	kind := Unknown
	switch host {
	case "imdb.com":
		if len(parts) == 2 && parts[0] == "title" && strings.HasPrefix(parts[1], "tt") {
			provider, value = "imdb", parts[1]
		}
	case "themoviedb.org", "tmdb.org":
		if len(parts) == 2 && (parts[0] == "movie" || parts[0] == "tv") {
			provider, value = "tmdb", strings.SplitN(parts[1], "-", 2)[0]
			if parts[0] == "movie" {
				kind = Movie
			} else {
				kind = Show
			}
		}
	case "thetvdb.com", "tvdb.com":
		if len(parts) == 3 && parts[0] == "dereferrer" && (parts[1] == "series" || parts[1] == "movie") {
			provider, value = "tvdb", parts[2]
			if parts[1] == "series" {
				kind = Show
			} else {
				kind = Movie
			}
		} else if u.Path == "/" || u.Path == "" || u.Path == "/index.php" {
			switch u.Query().Get("tab") {
			case "series":
				provider, value, kind = "tvdb", u.Query().Get("id"), Show
			case "movie":
				provider, value, kind = "tvdb", u.Query().Get("id"), Movie
			}
		}
	case "anidb.net":
		if len(parts) == 2 && parts[0] == "anime" {
			provider, value = "anidb", parts[1]
		}
	case "anilist.co", "myanimelist.net", "kitsu.io", "kitsu.app":
		if len(parts) >= 2 && len(parts) <= 3 && parts[0] == "anime" {
			value = parts[1]
			switch host {
			case "anilist.co":
				provider = "anilist"
			case "myanimelist.net":
				provider = "mal"
			default:
				provider = "kitsu"
			}
		}
	}
	id, ok := normalizeID(provider, value)
	if !ok {
		return Document{}, false
	}
	id.Source = "url"
	return Document{URLOnly: true, Records: []Record{{Kind: kind, IDs: []ProviderID{id}}}}, true
}

// NormalizeID returns a provider-qualified ID that the codec can represent.
// Exporters can omit unsupported or invalid IDs with a diagnostic instead
// of inventing a provider identifier or failing an otherwise useful NFO.
func NormalizeID(provider, value string) (ProviderID, bool) {
	return normalizeID(provider, value)
}
