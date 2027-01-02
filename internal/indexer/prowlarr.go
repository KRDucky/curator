package indexer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

var ErrPairing = errors.New("indexer sync is disabled or its key is invalid")

// PairProwlarr returns the new credential just once. Revocation leaves the
// existing feeds alone. Incoming credentials never grant library access.
func (s *Store) PairProwlarr(ctx context.Context, base string) (string, error) {
	if base == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM prowlarr_connection")
		return "", err
	}
	u, err := parseURL(base)
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Hostname() == "" || u.RawPath != "" || strings.Contains(u.Path, "..") {
		return "", refuse("enter the Prowlarr base URL without credentials, query or fragment")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(token))
	base = strings.TrimRight(u.String(), "/")
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO prowlarr_connection(base_url,token_hash) VALUES (?,?)
 ON CONFLICT (singleton) DO UPDATE SET base_url=excluded.base_url,token_hash=excluded.token_hash`, base, hash[:])
		if err != nil {
			return err
		}
		var conflict bool
		if err := tx.NewRaw("SELECT EXISTS(SELECT 1 FROM prowlarr_feeds WHERE regexp_replace(endpoint,'/[0-9]+/api$','')<>?)", base).Scan(ctx, &conflict); err != nil {
			return err
		}
		if conflict {
			return refuse("remove the previous Prowlarr feeds before changing servers")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) ProwlarrBase(ctx context.Context) (string, error) {
	var base string
	err := s.db.NewRaw("SELECT base_url FROM prowlarr_connection").Scan(ctx, &base)
	if db.IsNoRows(err) {
		return "", nil
	}
	return base, err
}

func prowlarrAuth(ctx context.Context, q bun.IDB, key string, lock bool) (string, error) {
	if len(key) != 32 {
		return "", ErrPairing
	}
	var pair struct {
		BaseURL   string
		TokenHash []byte
	}
	sql := "SELECT base_url,token_hash FROM prowlarr_connection"
	if lock {
		sql += " FOR UPDATE"
	}
	err := q.NewRaw(sql).Scan(ctx, &pair)
	if db.IsNoRows(err) {
		return "", ErrPairing
	}
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(key))
	if subtle.ConstantTimeCompare(pair.TokenHash, hash[:]) != 1 {
		return "", ErrPairing
	}
	return pair.BaseURL, nil
}

func (s *Store) AuthorizeProwlarr(ctx context.Context, key string) (string, error) {
	return prowlarrAuth(ctx, s.db, key, false)
}

type PushField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type PushResource struct {
	ID                      int         `json:"id"`
	Name                    string      `json:"name"`
	Implementation          string      `json:"implementation"`
	ConfigContract          string      `json:"configContract"`
	EnableRSS               bool        `json:"enableRss"`
	EnableAutomaticSearch   bool        `json:"enableAutomaticSearch"`
	EnableInteractiveSearch bool        `json:"enableInteractiveSearch"`
	Priority                int         `json:"priority"`
	Fields                  []PushField `json:"fields"`
	Tags                    []int       `json:"tags"`
}

func PushSchema(app string) []PushResource {
	var list []PushResource
	for _, kind := range []string{"Newznab", "Torznab"} {
		names := []string{"baseUrl", "apiPath", "apiKey", "categories", "additionalParameters"}
		if app == "sonarr" {
			names = append(names, "animeCategories", "animeStandardFormatSearch")
		}
		if kind == "Torznab" {
			names = append(names, "minimumSeeders", "seedCriteria.seedRatio", "seedCriteria.seedTime", "rejectBlocklistedTorrentHashesWhileGrabbing")
			if app == "sonarr" {
				names = append(names, "seedCriteria.seasonPackSeedTime")
			}
		}
		r := PushResource{Implementation: kind, ConfigContract: kind + "Settings", Tags: []int{}}
		for _, name := range names {
			r.Fields = append(r.Fields, PushField{Name: name})
		}
		list = append(list, r)
	}
	return list
}

func (r PushResource) value(name string) any {
	for _, f := range r.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

func (r PushResource) feed(app, base string, test bool) (New, PushResource, error) {
	invalid := func() (New, PushResource, error) {
		return New{}, PushResource{}, refuse("check the Prowlarr URL, indexer ID, API key and category fields")
	}
	if app != "sonarr" && app != "radarr" {
		return invalid()
	}
	src, _ := r.value("baseUrl").(string)
	key, _ := r.value("apiKey").(string)
	api, _ := r.value("apiPath").(string)
	prefix := base + "/"
	id := strings.TrimSuffix(strings.TrimPrefix(src, prefix), "/")
	n, err := strconv.ParseUint(id, 10, 31)
	if err != nil || (!test && n == 0) || !strings.HasPrefix(src, prefix) || api != "/api" || strings.TrimSpace(key) == "" || len(key) > secrets.MaxValueLength {
		return invalid()
	}
	if _, err := url.ParseRequestURI(src); err != nil {
		return invalid()
	}
	settings := DefaultSettings()
	settings.RSS, settings.Interactive, settings.Automatic = r.EnableRSS, r.EnableInteractiveSearch, r.EnableAutomaticSearch
	settings.Priority = r.Priority
	settings.Libraries = nil
	var protocol profile.Protocol
	schemas := PushSchema(app)
	result := schemas[0]
	switch r.Implementation {
	case "Newznab":
		protocol = profile.Usenet
	case "Torznab":
		protocol = profile.Torrent
		result = schemas[1]
	default:
		return invalid()
	}
	result.Name = clean(r.Name)
	result.EnableRSS, result.EnableAutomaticSearch, result.EnableInteractiveSearch = r.EnableRSS, r.EnableAutomaticSearch, r.EnableInteractiveSearch
	result.Priority = r.Priority
	// Rebuild from known fields. Never persist a raw request, even when it
	// includes duplicate keys, extras or a field the server doesn't understand.
	for i, f := range result.Fields {
		v := r.value(f.Name)
		raw, err := json.Marshal(v)
		if err != nil {
			return invalid()
		}
		switch f.Name {
		case "apiKey":
			v = "********"
		case "additionalParameters":
			v = ""
		case "categories", "animeCategories":
			var cats []int
			if json.Unmarshal(raw, &cats) != nil {
				return invalid()
			}
			if cats == nil {
				cats = []int{}
			}
			if len(cats) > 0 {
				switch {
				case app == "radarr":
					settings.Libraries = []metadata.Library{metadata.LibraryMovies, metadata.LibraryAnimeMovies}
				case f.Name == "animeCategories":
					settings.Libraries = append(settings.Libraries, metadata.LibraryAnime)
				default:
					settings.Libraries = append(settings.Libraries, metadata.LibraryTV)
				}
				settings.Categories = append(settings.Categories, cats...)
			}
			v = cats
		case "minimumSeeders", "seedCriteria.seedTime", "seedCriteria.seasonPackSeedTime":
			var number int
			if json.Unmarshal(raw, &number) != nil {
				return invalid()
			}
			if f.Name == "minimumSeeders" {
				settings.MinSeeders = number
			} else if f.Name == "seedCriteria.seedTime" {
				settings.SeedMinutes = number
			}
		case "seedCriteria.seedRatio":
			if json.Unmarshal(raw, &settings.SeedRatio) != nil {
				return invalid()
			}
		case "animeStandardFormatSearch", "rejectBlocklistedTorrentHashesWhileGrabbing":
			if _, ok := v.(bool); v != nil && !ok {
				return invalid()
			}
		}
		result.Fields[i].Value = v
	}
	if !test {
		if result.Name == "" {
			return invalid()
		}
		if err := settings.check(protocol); err != nil {
			return New{}, PushResource{}, err
		}
	}
	return New{Name: result.Name, Protocol: protocol, URL: prefix + id + "/api", Key: key, Settings: settings}, result, nil
}

func (s *Store) Pushed(ctx context.Context, app string, id int) ([]PushResource, error) {
	var rows []struct {
		ID       int
		Resource PushResource
	}
	err := s.db.NewRaw("SELECT id,resource FROM prowlarr_feeds WHERE app=? AND (?=0 OR id=?) ORDER BY id", app, id, id).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make([]PushResource, 0, len(rows))
	for _, r := range rows {
		r.Resource.ID = r.ID
		out = append(out, r.Resource)
	}
	return out, nil
}

// A zero ID is a create. Repeating a POST for the same endpoint is safe.
// Only indexers owned by the caller's application can be changed.
func (s *Store) Push(ctx context.Context, token, app string, id int, r *PushResource, test bool) (PushResource, error) {
	var result PushResource
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		base, err := prowlarrAuth(ctx, tx, token, true)
		if err != nil {
			return err
		}
		if r == nil && id <= 0 {
			return ErrNotFound
		}
		var n New
		if r != nil {
			n, result, err = r.feed(app, base, test)
			if err != nil || test {
				return err
			}
		}
		var mapped struct {
			ID        int
			IndexerID uuid.UUID
		}
		err = tx.NewRaw("SELECT id,indexer_id FROM prowlarr_feeds WHERE app=? AND (id=? OR (?=0 AND endpoint=?))", app, id, id, n.URL).Scan(ctx, &mapped)
		if err != nil && !db.IsNoRows(err) {
			return err
		}
		if mapped.ID == 0 && id != 0 {
			return ErrNotFound
		}
		keys := s.keys.With(tx)
		var ix Indexer
		if mapped.ID > 0 {
			if err := tx.NewSelect().Model(&ix).Where("id=?", mapped.IndexerID).For("UPDATE").Scan(ctx); err != nil {
				return notFound(err)
			}
			if r == nil {
				if _, err := tx.NewDelete().Model(&ix).WherePK().Exec(ctx); err != nil {
					return err
				}
				return keys.Delete(ctx, secrets.IndexerKey(ix.ID))
			}
			if ix.URL != n.URL || ix.Protocol != n.Protocol {
				return refuse("remove the old indexer before changing its address or protocol")
			}
			n.Settings.GrabLimit, n.Settings.RequestLimit = ix.Settings.GrabLimit, ix.Settings.RequestLimit
		} else {
			if n.Key == "********" {
				return refuse("an API key is required for a new feed")
			}
			ix.ID, ix.CreatedAt = db.NewID(), s.now()
		}
		ix.Name, ix.Protocol, ix.URL, ix.Settings, ix.UpdatedAt = n.Name, n.Protocol, n.URL, n.Settings, s.now()
		ix.clearFailure()
		if mapped.ID == 0 {
			_, err = tx.NewInsert().Model(&ix).Exec(ctx)
		} else {
			_, err = tx.NewUpdate().Model(&ix).WherePK().Exec(ctx)
		}
		if err != nil {
			return err
		}
		if n.Key != "********" {
			if err := keys.Set(ctx, secrets.IndexerKey(ix.ID), n.Key); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.NewRaw(`INSERT INTO prowlarr_feeds(app,indexer_id,endpoint,resource) VALUES (?,?,?,?::jsonb)
 ON CONFLICT (indexer_id) DO UPDATE SET resource=excluded.resource RETURNING id`, app, ix.ID, ix.URL, string(raw)).Scan(ctx, &result.ID)
	})
	return result, err
}
