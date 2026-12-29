package importer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
)

// goneAfter is how long a client must not list a download before it counts as
// removed there: one that has just started may list nothing.
const goneAfter = 10 * time.Minute

// follow asks the clients how the downloads are doing. A client that is down
// doesn't keep the others from being asked.
func (s *Service) follow(ctx context.Context) error {
	all, err := s.downloads.Following(ctx)
	if err != nil {
		return err
	}
	of := map[uuid.UUID][]search.Download{}
	for _, d := range all {
		if d.ClientID != nil && follows(d) {
			of[*d.ClientID] = append(of[*d.ClientID], d)
		}
	}
	if len(of) == 0 {
		return nil
	}
	list, err := s.clients.List(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, c := range list {
		if ds := of[c.ID]; len(ds) > 0 {
			if err := s.ask(ctx, c, ds); err != nil {
				failed = append(failed, fmt.Errorf("follow the downloads of %s: %w", c.Name, err))
			}
		}
	}
	return errors.Join(failed...)
}

// follows reports whether what the client says can still change d. An import
// that needs the user doesn't go on by itself.
func follows(d search.Download) bool {
	switch d.State {
	case search.Downloading, search.Seeding:
		return true
	case search.Blocked:
		return d.ClientState == downloadclient.Blocked || d.Path == ""
	}
	return false
}

func (s *Service) ask(ctx context.Context, c downloadclient.Listed, ds []search.Download) error {
	ids := make([]string, len(ds))
	for i, d := range ds {
		ids[i] = d.ItemID
	}
	items, err := s.clients.Items(ctx, c.ID, ids)
	var down *downloadclient.Error
	if err != nil && !errors.As(err, &down) {
		return err
	}
	for _, d := range ds {
		was := d.State
		it, found := items[d.ItemID]
		switch {
		case down != nil:
			d.Note = down.Error()
		case d.InLibrary && (!found || it.State == downloadclient.Failed):
			d.State, d.Reason, d.Note = search.Imported, "", ""
		case !found:
			s.missing(&d)
		default:
			d.GoneSince = nil
			goal := c.Settings
			if d.Protocol == profile.Torrent && it.State == downloadclient.Seeding {
				if goal, err = s.goal(ctx, c.Settings, d); err != nil {
					return err
				}
			}
			heard(&d, it, c.Settings, goal)
		}
		changed, err := s.downloads.Advance(ctx, d, was)
		if err != nil {
			return err
		}
		if changed && d.State != was {
			s.log.Info("download moved on", "title", d.Title, "release", d.ReleaseName, "client", d.Client, "state", string(d.State), "reason", d.Reason)
			if d.State == search.DownloadFailed && s.failed != nil {
				if err := s.failed(ctx, d); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// missing notes that the client doesn't list a download, and gives it up after
// a while. That isn't the release's fault.
func (s *Service) missing(d *search.Download) {
	now := s.now().UTC()
	if d.GoneSince == nil {
		d.GoneSince = &now
	}
	d.Note = "it isn't in " + d.Client + " at the moment"
	if now.Sub(*d.GoneSince) >= goneAfter {
		d.State, d.Reason, d.Note = search.Removed, "It isn't in "+d.Client+" any more", ""
	}
}

// heard brings a download up to date with what its client says of it.
func heard(d *search.Download, it downloadclient.Item, settings, goal downloadclient.Settings) {
	d.ClientState, d.Left, d.Note, d.Reason = it.State, max(it.Left, 0), it.Reason, ""
	if it.Size > 0 {
		d.Size = it.Size
	}
	if d.InLibrary {
		// Hardlinked, and only waits for its goal; a stopped one is past it.
		if it.State == downloadclient.Completed || it.State == downloadclient.Seeding && (d.ImportNow || goal.SeededEnough(it)) {
			d.State = search.Importing
		} else if it.State == downloadclient.Seeding {
			d.Note = seeded(it, goal)
		}
		return
	}
	switch it.State {
	case downloadclient.Failed:
		d.State, d.Reason, d.Note, d.NeverAgain = search.DownloadFailed, it.Reason, "", true
		if strings.TrimSpace(d.Reason) == "" {
			d.Reason = d.Client + " says that it failed"
		}
		return
	case downloadclient.Blocked:
		d.State, d.Reason, d.Note = search.Blocked, it.Reason, ""
		if strings.TrimSpace(d.Reason) == "" {
			d.Reason = d.Client + " needs you to look at it"
		}
		return
	case downloadclient.Seeding, downloadclient.Completed:
	default:
		d.State = search.Downloading
		return
	}
	d.Path = ""
	if it.Path == "" {
		d.State, d.Reason, d.Note = search.Blocked, it.Reason, ""
		if d.Reason == "" {
			d.Reason = d.Client + " doesn't say where the files are"
		}
		return
	}
	local, err := settings.Local(it.Path)
	if err != nil {
		d.State, d.Reason = search.Blocked, err.Error()
		return
	}
	d.Path = local
	// A torrent that is stopped in its client doesn't get any closer to its goal.
	if it.State == downloadclient.Seeding && (settings.Import == downloadclient.MoveAfterSeeding || settings.Import == downloadclient.HardlinkNow && d.NoLink) &&
		!d.ImportNow && !goal.SeededEnough(it) {
		d.State, d.Note = search.Seeding, seeded(it, goal)
		if d.NoLink {
			d.Note += "; " + noLink
		}
		return
	}
	d.State = search.Importing
}

// goal is when a torrent has seeded enough: by its indexer's rules if it has
// any, because private trackers insist on them, else by its client's.
func (s *Service) goal(ctx context.Context, c downloadclient.Settings, d search.Download) (downloadclient.Settings, error) {
	if d.IndexerID == nil {
		return c, nil
	}
	var ix struct {
		Settings indexer.Settings `bun:"settings,type:jsonb"`
	}
	if err := s.db.Bun.NewSelect().Table("indexers").Column("settings").Where("id = ?", *d.IndexerID).Scan(ctx, &ix); err != nil {
		return c, err
	}
	ratio, minutes := ix.Settings.SeedRatio, ix.Settings.SeedMinutes
	switch {
	case ratio > 0 && minutes > 0:
		if c.StopWhen != downloadclient.Both {
			c.StopWhen = downloadclient.Either
		}
	case ratio > 0:
		c.StopWhen = downloadclient.RatioOnly
	case minutes > 0:
		c.StopWhen = downloadclient.TimeOnly
	default:
		return c, nil
	}
	c.Ratio, c.SeedMinutes = ratio, minutes
	return c, nil
}

// seeded says how far a torrent is from its goal.
func seeded(it downloadclient.Item, g downloadclient.Settings) string {
	ratio := fmt.Sprintf("ratio %.2f of %g", it.Ratio, g.Ratio)
	long := fmt.Sprintf("%s of %s", hours(it.Seeded), hours(time.Duration(g.SeedMinutes)*time.Minute))
	switch g.StopWhen {
	case downloadclient.RatioOnly:
		return "seeding: " + ratio
	case downloadclient.TimeOnly:
		return "seeding: " + long
	case downloadclient.Both:
		return "seeding: " + ratio + " and " + long
	}
	return "seeding: " + ratio + " or " + long
}

func hours(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h", int(d.Hours()))
}
