// Package importer follows downloads at their clients and brings the finished
// ones into the library. It's the only part of Curator that puts new media
// files there.
package importer

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/search"
)

// Clients are the download clients. *downloadclient.Service with its store is
// one, see ClientsOf.
type Clients interface {
	List(ctx context.Context) ([]downloadclient.Listed, error)
	Items(ctx context.Context, client uuid.UUID, ids []string) (map[string]downloadclient.Item, error)
	Remove(ctx context.Context, client uuid.UUID, id string, files bool) error
}

type clients struct{ *downloadclient.Service }

func (c clients) List(ctx context.Context) ([]downloadclient.Listed, error) {
	return c.Store().List(ctx)
}

// ClientsOf makes a download client service usable here.
func ClientsOf(s *downloadclient.Service) Clients { return clients{s} }

// Config builds a Service.
type Config struct {
	DB        *db.DB
	Downloads *search.Store
	Clients   Clients
	Now       func() time.Time
	Log       *slog.Logger
}

// Service follows and imports downloads.
type Service struct {
	db        *db.DB
	downloads *search.Store
	clients   Clients
	now       func() time.Time
	log       *slog.Logger
}

// NewService returns a Service.
func NewService(c Config) *Service {
	s := &Service{db: c.DB, downloads: c.Downloads, clients: c.Clients, now: c.Now, log: c.Log}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s
}
