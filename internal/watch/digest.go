package watch

import (
	"context"
	"sort"
	"time"
)

// Digest is a workspace's open proposals, grouped like the dashboard's
// Watcher view: a proposal and the later ones that repeat it are one entry.
type Digest struct {
	WorkspaceID string
	Entries     []DigestEntry
}

// DigestEntry is one open proposal (its newest copy) and how often it was
// made.
type DigestEntry struct {
	Target, Name, Change string
	Count, Items         int
}

// DigestNotifier sends the weekly digest (the Slack relay).
type DigestNotifier interface {
	WatchDigest(ctx context.Context, d Digest)
}

// SetDigestNotifier installs the digest's sender; none = no digest.
func (s *Service) SetDigestNotifier(n DigestNotifier) { s.digest = n }

// The digest goes out on Mondays from digestHour (UTC), once a week per
// workspace with open proposals.
const (
	digestHour       = 8
	digestEvery      = 6 * 24 * time.Hour
	MaxDigestEntries = 10
)

// maybeDigest sends the week's digests when they are due. A digest is
// recorded as sent before it is sent: a failed post is not repeated within
// the week (the dashboard holds the proposals either way).
func (s *Service) maybeDigest(ctx context.Context) error {
	if s.digest == nil {
		return nil
	}
	now := s.now().UTC()
	if now.Weekday() != time.Monday || now.Hour() < digestHour {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT p.workspace_id FROM watch_proposals p
		WHERE NOT EXISTS (SELECT 1 FROM watch_proposal_updates u WHERE u.proposal_id = p.id)
		  AND NOT EXISTS (SELECT 1 FROM watch_digests d WHERE d.workspace_id = p.workspace_id AND d.sent_ms > ?)`+notSetup,
		now.Add(-digestEvery).UnixMilli())
	if err != nil {
		return err
	}
	var wss []string
	for rows.Next() {
		var ws string
		if err := rows.Scan(&ws); err != nil {
			_ = rows.Close()
			return err
		}
		wss = append(wss, ws)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, ws := range wss {
		all, err := s.proposals(ctx, `WHERE p.workspace_id = ?`+notSetup, ws)
		if err != nil {
			return err
		}
		entries := openGroups(all)
		if len(entries) == 0 {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO watch_digests (workspace_id, sent_ms) VALUES (?, ?)
			ON CONFLICT (workspace_id) DO UPDATE SET sent_ms = excluded.sent_ms`, ws, now.UnixMilli()); err != nil {
			return err
		}
		s.digest.WatchDigest(ctx, Digest{WorkspaceID: ws, Entries: entries})
	}
	return nil
}

// openGroups groups proposals (newest first) by the first proposal their
// same_as chain names, and keeps the groups with an open copy, most
// repeated first.
func openGroups(all []Proposal) []DigestEntry {
	root := rootFinder(all)
	type group struct {
		head  *Proposal
		count int
		items map[string]bool
		order int
	}
	groups := map[string]*group{}
	for i := range all {
		p := &all[i]
		r := root(p)
		g := groups[r]
		if g == nil {
			g = &group{items: map[string]bool{}, order: len(groups)}
			groups[r] = g
		}
		g.count++
		g.items[p.ItemID] = true
		if p.State == StateOpen && g.head == nil {
			g.head = p
		}
	}
	var open []*group
	for _, g := range groups {
		if g.head != nil {
			open = append(open, g)
		}
	}
	// Most repeated first, then the newest.
	sort.Slice(open, func(i, j int) bool {
		if open[i].count != open[j].count {
			return open[i].count > open[j].count
		}
		return open[i].order < open[j].order
	})
	out := make([]DigestEntry, 0, len(open))
	for _, g := range open {
		out = append(out, DigestEntry{Target: g.head.Target, Name: g.head.Name, Change: g.head.Change, Count: g.count, Items: len(g.items)})
	}
	return out
}
