// Package anidb reads anime from AniDB's HTTP API (DESIGN.md "AniDB").
//
// AniDB bans an address that asks too often or asks twice for the same
// thing, so nothing outside this package's queue may contact it. Callers say
// what they want with Want and read stored answers; Step, run by one
// recurring job, sends at most one request when the limits allow it. The
// queue, the request times and any pause are in the database, so a restart
// changes nothing. The shared client in package provider isn't used here:
// its limits are forgotten on restart, and it retries.
package anidb

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/secrets"
)

// Client and ClientVersion are Curator's registration at AniDB, which every
// request has to carry. Client is a variable only so that tests which start
// the whole app can empty it: without it Curator never contacts AniDB.
var Client = "curatorclient"

const ClientVersion = 1

// Variables only so that web/tests can point the built app away from AniDB.
var (
	apiURL    = "http://api.anidb.net:9001/httpapi" // AniDB offers the API over plain HTTP only
	titlesURL = "https://anidb.net/api/anime-titles.xml.gz"
)

// Config builds a Service.
type Config struct {
	DB    *db.DB          // required
	Store *metadata.Store // required; keeps the answers
	// Client and Version are AniDB's registration; empty means not set up.
	Client  string
	Version int
	// UserAgent is sent with every request.
	UserAgent string
	// Key makes names comparable for the title list.
	Key func(string) string
	// Links lists the library's anime.
	Links func(ctx context.Context) ([]Link, error)
	// Answered runs after an anime's details were stored.
	Answered func(ctx context.Context, id metadata.ID) error
	// Secrets keeps the account of the file check; nil: there is no check.
	Secrets *secrets.Store
	Log     *slog.Logger

	// For tests.
	APIURL, TitlesURL, UDPAddr string
	Now                        func() time.Time
}

// Service is AniDB. Safe for concurrent use.
type Service struct {
	db       *bun.DB
	store    *metadata.Store
	client   string
	version  int
	agent    string
	key      func(string) string
	links    func(ctx context.Context) ([]Link, error)
	answered func(ctx context.Context, id metadata.ID) error
	log      *slog.Logger
	api      string
	list     string
	now      func() time.Time
	http     *http.Client

	openedGap, restGap time.Duration // the limits, except in the job's test

	secrets *secrets.Store
	udpTo   string
	udpGap  time.Duration
	udpWait time.Duration
	udpMu   sync.Mutex // held while a file is looked up; guards udp
	udp     *udpConn

	mu    sync.Mutex // guards names
	names *names
}

// requestTimeout has to stay well under lease: a request that is still
// running must never lose its place to another.
const requestTimeout = time.Minute

// New returns a Service.
func New(cfg Config) *Service {
	s := &Service{
		db: cfg.DB.Bun, store: cfg.Store, client: cfg.Client, version: cfg.Version, agent: cfg.UserAgent,
		key: cfg.Key, links: cfg.Links, answered: cfg.Answered, log: cfg.Log, api: cfg.APIURL, list: cfg.TitlesURL, now: cfg.Now,
		openedGap: openedGap, restGap: restGap,
		secrets: cfg.Secrets, udpTo: cfg.UDPAddr, udpGap: udpGap, udpWait: udpAnswer,
	}
	if s.udpTo == "" {
		s.udpTo = udpAddr
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	s.log = s.log.With("component", "anidb")
	if s.now == nil {
		s.now = time.Now
	}
	if s.api == "" {
		s.api = apiURL
	}
	if s.list == "" {
		s.list = titlesURL
	}
	if s.key == nil {
		s.key = func(n string) string { return n }
	}
	// One step has to be one request. Go resends by itself on a reused
	// connection and on HTTP/2, and follows redirects, so all three are off.
	s.http = &http.Client{
		Timeout: requestTimeout,
		Transport: &http.Transport{
			Proxy:              http.ProxyFromEnvironment,
			DisableKeepAlives:  true,
			DisableCompression: true, // answers are gzip whether asked for or not
			TLSNextProto:       map[string]func(string, *tls.Conn) http.RoundTripper{},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s
}

// clientOf is the client requests go out with: the user's own, or Curator's.
func (s *Service) clientOf(st state) (string, int) {
	if st.Client != "" {
		return st.Client, st.ClientVersion
	}
	if s.version < 1 {
		return "", 0
	}
	return s.client, s.version
}

// notReady says why AniDB can't be asked at all.
func (s *Service) notReady(st state) string {
	if client, _ := s.clientOf(st); client == "" {
		return "this version of Curator has no AniDB client registration yet"
	}
	return ""
}

var errBanned = errors.New("AniDB answered “Banned”")

// errMissing means AniDB has no such anime. That's an answer, not a failure.
var errMissing = errors.New("AniDB doesn't have this anime")
