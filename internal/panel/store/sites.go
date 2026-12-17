package store

import (
	"database/sql"
	"errors"
	"maps"
	"strconv"
	"strings"
	"time"
)

// Site is a bot's own web server, published at https://<Slug>.<panel domain>: the panel
// proxies it to 127.0.0.1:<Port> on the bot's machine. A disabled site keeps its slug
// (reserved) and port, so turning it back on needs no new choice.
type Site struct {
	Enabled bool
	Slug    string // "" = never chosen
	Port    int
}

// SiteEntry is an enabled site as the proxy routes it.
type SiteEntry struct {
	BotID, NodeID, Slug string
	Port                int
}

var (
	// ErrSlugTaken: another bot already has this slug (enabled or not).
	ErrSlugTaken = errors.New("slug em uso")
	// ErrPortTaken: an enabled site of another bot on the same machine uses this port.
	ErrPortTaken = errors.New("porta em uso")
)

// OnBotsChanged registers fn to run after every write that can change which sites exist or
// where they live: a site saved, a bot created with a site, moved to another machine or
// deleted. It runs synchronously, after the write is committed, on the writer's goroutine.
func (s *Store) OnBotsChanged(fn func()) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.hooks = append(s.hooks, fn)
}

func (s *Store) botsChanged() {
	s.hookMu.Lock()
	hooks := append([]func(){}, s.hooks...)
	s.hookMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// SetBotSite saves the bot's site. The slug (when not "") must be free among all other bots
// (ErrSlugTaken); an enabled site's port must not be used by an enabled site of another bot
// on the same machine (ErrPortTaken). The checks and the write are one transaction.
func (s *Store) SetBotSite(botID string, site Site) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var node string
	err = tx.QueryRow(`SELECT node_id FROM bots WHERE id=?`, botID).Scan(&node)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if site.Slug != "" {
		if taken, err := exists(tx, `SELECT 1 FROM bots WHERE site_slug=? AND id<>?`, site.Slug, botID); err != nil {
			return err
		} else if taken {
			return ErrSlugTaken
		}
	}
	if site.Enabled {
		if taken, err := exists(tx, portTakenQuery, node, site.Port, botID); err != nil {
			return err
		} else if taken {
			return ErrPortTaken
		}
	}
	_, err = tx.Exec(`UPDATE bots SET site_enabled=?, site_slug=?, site_port=?, updated_at=? WHERE id=?`,
		b2i(site.Enabled), site.Slug, site.Port, ts(time.Now()), botID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrSlugTaken
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.botsChanged()
	return nil
}

const portTakenQuery = `SELECT 1 FROM bots WHERE node_id=? AND site_enabled=1 AND site_port=? AND id<>?`

// SitePortTaken reports whether an enabled site of a bot other than exceptBot uses port on
// nodeID (a bot moving there with its site would clash).
func (s *Store) SitePortTaken(nodeID string, port int, exceptBot string) (bool, error) {
	return exists(s.db, portTakenQuery, nodeID, port, exceptBot)
}

type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func exists(q queryRower, query string, args ...any) (bool, error) {
	var one int
	err := q.QueryRow(query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ListSites returns every enabled site with a slug.
func (s *Store) ListSites() ([]SiteEntry, error) {
	rows, err := s.db.Query(`SELECT id, node_id, site_slug, site_port FROM bots WHERE site_enabled=1 AND site_slug<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SiteEntry
	for rows.Next() {
		var e SiteEntry
		if err := rows.Scan(&e.BotID, &e.NodeID, &e.Slug, &e.Port); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// WithSitePort returns env as the bot's machine must get it: with PORT=<site port> when the
// bot's site is enabled (it wins over a PORT the user set). env itself is not changed.
func WithSitePort(env map[string]string, b Bot) map[string]string {
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	if b.Site.Enabled && b.Site.Port > 0 {
		out["PORT"] = strconv.Itoa(b.Site.Port)
	}
	return out
}

// AgentEnv is the bot's stored env as its machine must get it (WithSitePort). Every path
// that sends a bot's env to an agent (deploy, update, rollback, restore, move) uses it.
func (s *Store) AgentEnv(b Bot) (map[string]string, error) {
	env, err := s.GetEnv(b.ID)
	if err != nil {
		return nil, err
	}
	return WithSitePort(env, b), nil
}
