// Package store is the panel's SQLite persistence layer.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"litehost/internal/panel/secret"
	"litehost/internal/protocol"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("não encontrado")

type Node struct {
	ID, Name, TokenHash, Hostname, AgentVersion string
	IsLocal                                     bool
	TotalMB, SwapMB, CPUs                       int
	CreatedAt, LastSeen                         time.Time
	IP, Description, Icon, Color                string
	Account                                     string // the cloud account the VPS belongs to ("" = not set)
}

type Bot struct {
	ID, Name, NodeID string
	Language         protocol.Language
	Entry            string
	MemoryMB         int
	Enabled          bool
	Status           protocol.BotStatus
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Site             Site // the bot's own web server, published on a subdomain (SetBotSite)
}

type Store struct {
	db  *sql.DB
	box *secret.Box

	hookMu sync.Mutex
	hooks  []func() // OnBotsChanged
}

// Open opens (creating if needed) the database and runs migrations.
func Open(path string, box *secret.Box) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	dsn := "file:" + url.PathEscape(path) + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, box: box}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// DB is the underlying database, for the panel backup's VACUUM INTO snapshot.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER PRIMARY KEY)`); err != nil {
		return err
	}
	var cur int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_version`).Scan(&cur); err != nil {
		return err
	}
	for i := cur; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migração %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_version(version) VALUES (?)`, i+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func ts(t time.Time) int64 { return t.Unix() }

func fromTS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

func checkAffected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- nodes ----

const nodeCols = `id, name, token_hash, hostname, agent_version, is_local, total_mb, swap_mb, cpus, created_at, last_seen, ip, description, icon, color, account`

type scanner interface{ Scan(...any) error }

func scanNode(r scanner) (Node, error) {
	var n Node
	var local int
	var created, seen int64
	if err := r.Scan(&n.ID, &n.Name, &n.TokenHash, &n.Hostname, &n.AgentVersion, &local,
		&n.TotalMB, &n.SwapMB, &n.CPUs, &created, &seen, &n.IP, &n.Description, &n.Icon, &n.Color, &n.Account); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Node{}, ErrNotFound
		}
		return Node{}, err
	}
	n.IsLocal = local != 0
	n.CreatedAt, n.LastSeen = fromTS(created), fromTS(seen)
	return n, nil
}

func (s *Store) CreateNode(name, tokenHash string, isLocal bool) (Node, error) {
	id := protocol.NewBotID()
	now := time.Now()
	if _, err := s.db.Exec(`INSERT INTO nodes(id, name, token_hash, is_local, created_at) VALUES (?,?,?,?,?)`,
		id, name, tokenHash, b2i(isLocal), ts(now)); err != nil {
		return Node{}, err
	}
	return scanNode(s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE id=?`, id))
}

// SetNodeToken replaces a node's agent token (hash): the agent holding the old token can no
// longer connect. Used when the panel's own machine is reinstalled from a panel backup.
func (s *Store) SetNodeToken(id, tokenHash string) error {
	return checkAffected(s.db.Exec(`UPDATE nodes SET token_hash=? WHERE id=?`, tokenHash, id))
}

func (s *Store) NodeByTokenHash(h string) (Node, error) {
	return scanNode(s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE token_hash=? AND removed_at=0`, h))
}

// ListNodes returns the machines (not the removed ones that only their remaining bots still
// refer to; see RemoveNode).
func (s *Store) ListNodes() ([]Node, error) {
	rows, err := s.db.Query(`SELECT ` + nodeCols + ` FROM nodes WHERE removed_at=0 ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) UpdateNodeInfo(id string, h protocol.Hello, seen time.Time) error {
	return checkAffected(s.db.Exec(`UPDATE nodes SET hostname=?, agent_version=?, total_mb=?, swap_mb=?, cpus=?, last_seen=? WHERE id=?`,
		h.Hostname, h.AgentVersion, h.TotalMB, h.SwapMB, h.CPUs, ts(seen), id))
}

// SetNodeLastSeen records when the node was last connected (set on hello and on disconnect).
func (s *Store) SetNodeLastSeen(id string, seen time.Time) error {
	return checkAffected(s.db.Exec(`UPDATE nodes SET last_seen=? WHERE id=?`, ts(seen), id))
}

// SetNodeIP records the address the node's agent last connected from.
func (s *Store) SetNodeIP(id, ip string) error {
	return checkAffected(s.db.Exec(`UPDATE nodes SET ip=? WHERE id=?`, ip, id))
}

// NodeMeta are the owner-editable fields of a node.
type NodeMeta struct {
	Name, Description, Icon, Color, Account string
}

// UpdateNodeMeta sets the owner-editable fields of a node and returns the updated row.
func (s *Store) UpdateNodeMeta(id string, m NodeMeta) (Node, error) {
	if err := checkAffected(s.db.Exec(`UPDATE nodes SET name=?, description=?, icon=?, color=?, account=? WHERE id=? AND removed_at=0`,
		m.Name, m.Description, m.Icon, m.Color, m.Account, id)); err != nil {
		return Node{}, err
	}
	return scanNode(s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE id=?`, id))
}

func (s *Store) DeleteNode(id string) error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM bots WHERE node_id=?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New("Remova os bots desta máquina primeiro.")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkAffected(tx.Exec(`DELETE FROM nodes WHERE id=?`, id)); err != nil {
		return err
	}
	// The copies kept on a removed machine are gone with it.
	if _, err := tx.Exec(`DELETE FROM backups WHERE node_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bot_tombstones WHERE node_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveNode removes a machine whose remaining bots stay in the panel (they keep backups on
// other machines, so they can still be restored elsewhere). The copies kept on the machine
// and its tombstones go, as with DeleteNode. With no bot left the row is deleted (retired is
// false); otherwise it is retired: hidden from ListNodes, its token revoked, kept only as
// the bots' machine until the last of them is restored elsewhere or deleted (purgeRemoved).
func (s *Store) RemoveNode(id string) (retired bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM nodes WHERE id=? AND removed_at=0`, id).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM backups WHERE node_id=?`, id); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM bot_tombstones WHERE node_id=?`, id); err != nil {
		return false, err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM bots WHERE node_id=?`, id).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		_, err = tx.Exec(`DELETE FROM nodes WHERE id=?`, id)
	} else {
		_, err = tx.Exec(`UPDATE nodes SET removed_at=?, token_hash=? WHERE id=?`, ts(time.Now()), "removida:"+id, id)
	}
	if err != nil {
		return false, err
	}
	return n > 0, tx.Commit()
}

// ForgetNodeCopies forgets the backups a machine holds and its tombstones: its disk is new
// (the panel's machine reinstalled), so those files and copies no longer exist there. It
// returns how many backup records went.
func (s *Store) ForgetNodeCopies(nodeID string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM backups WHERE node_id=?`, nodeID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM bot_tombstones WHERE node_id=?`, nodeID); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// execer is a *sql.DB or *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// purgeRemoved forgets removed machines (RemoveNode) that no bot refers to any more, and the
// tombstones on removed machines (they never connect again).
func purgeRemoved(x execer) error {
	if _, err := x.Exec(`DELETE FROM bot_tombstones WHERE node_id IN (SELECT id FROM nodes WHERE removed_at<>0)`); err != nil {
		return err
	}
	_, err := x.Exec(`DELETE FROM nodes WHERE removed_at<>0 AND id NOT IN (SELECT node_id FROM bots)`)
	return err
}

// BackedUpBots counts, per machine, its bots that have a successful backup kept on another
// machine (those a removal of the machine keeps by default).
func (s *Store) BackedUpBots() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT t.node_id, COUNT(DISTINCT t.id) FROM bots t JOIN backups b ON b.bot_id=t.id
		WHERE b.status=? AND b.node_id<>t.node_id AND b.node_id<>'' GROUP BY t.node_id`, BackupOK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// HasBackupElsewhere reports whether the bot has a successful backup kept on a machine other
// than nodeID.
func (s *Store) HasBackupElsewhere(botID, nodeID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM backups WHERE bot_id=? AND status=? AND node_id<>? AND node_id<>''`,
		botID, BackupOK, nodeID).Scan(&n)
	return n > 0, err
}

// ---- bots ----

const botCols = `id, name, node_id, language, entry, memory_mb, enabled, status, created_at, updated_at, site_enabled, site_slug, site_port`

func scanBot(r scanner) (Bot, error) {
	var b Bot
	var en, siteOn int
	var created, updated int64
	if err := r.Scan(&b.ID, &b.Name, &b.NodeID, &b.Language, &b.Entry, &b.MemoryMB, &en, &b.Status, &created, &updated,
		&siteOn, &b.Site.Slug, &b.Site.Port); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Bot{}, ErrNotFound
		}
		return Bot{}, err
	}
	b.Enabled = en != 0
	b.Site.Enabled = siteOn != 0
	b.CreatedAt, b.UpdatedAt = fromTS(created), fromTS(updated)
	return b, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) CreateBot(b Bot) error {
	now := ts(time.Now())
	status := b.Status
	if status == "" {
		status = protocol.StatusStopped
	}
	_, err := s.db.Exec(`INSERT INTO bots(`+botCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.Name, b.NodeID, string(b.Language), b.Entry, b.MemoryMB, b2i(b.Enabled), string(status), now, now,
		b2i(b.Site.Enabled), b.Site.Slug, b.Site.Port)
	if err == nil && b.Site != (Site{}) {
		s.botsChanged()
	}
	return err
}

func (s *Store) GetBot(id string) (Bot, error) {
	return scanBot(s.db.QueryRow(`SELECT `+botCols+` FROM bots WHERE id=?`, id))
}

func (s *Store) ListBots() ([]Bot, error) {
	rows, err := s.db.Query(`SELECT ` + botCols + ` FROM bots ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bot
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpdateBot updates name, node, language, entry, memory and enabled.
func (s *Store) UpdateBot(b Bot) error {
	return checkAffected(s.db.Exec(`UPDATE bots SET name=?, node_id=?, language=?, entry=?, memory_mb=?, enabled=?, updated_at=? WHERE id=?`,
		b.Name, b.NodeID, string(b.Language), b.Entry, b.MemoryMB, b2i(b.Enabled), ts(time.Now()), b.ID))
}

// SetBotEnabled sets only the enabled flag, so it cannot revert a concurrent settings change.
func (s *Store) SetBotEnabled(id string, enabled bool) error {
	return checkAffected(s.db.Exec(`UPDATE bots SET enabled=?, updated_at=? WHERE id=?`, b2i(enabled), ts(time.Now()), id))
}

// SetBotNode moves the bot to another node (after a move or a restore on another machine)
// with status st in one write, so a status the new machine reports afterwards is never
// overwritten. In the same transaction the copy on the old node is tombstoned (deleted when
// that machine connects, unless the caller deletes it first and drops the tombstone) and a
// tombstone of the bot on the new node is dropped (it lives there now). Nothing else of the
// bot changes.
func (s *Store) SetBotNode(id, nodeID string, st protocol.BotStatus) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old string
	err = tx.QueryRow(`SELECT node_id FROM bots WHERE id=?`, id).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	now := ts(time.Now())
	if _, err := tx.Exec(`UPDATE bots SET node_id=?, status=?, updated_at=? WHERE id=?`, nodeID, string(st), now, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bot_tombstones WHERE bot_id=? AND node_id=?`, id, nodeID); err != nil {
		return err
	}
	if old != nodeID {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO bot_tombstones(bot_id, node_id, created_at) VALUES (?,?,?)`, id, old, now); err != nil {
			return err
		}
	}
	if err := purgeRemoved(tx); err != nil { // the bot may have been the last of a removed machine
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.botsChanged() // a bot site now lives on another machine
	return nil
}

func (s *Store) SetBotStatus(id string, st protocol.BotStatus) error {
	return checkAffected(s.db.Exec(`UPDATE bots SET status=?, updated_at=? WHERE id=?`, string(st), ts(time.Now()), id))
}

func (s *Store) DeleteBot(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkAffected(tx.Exec(`DELETE FROM bots WHERE id=?`, id)); err != nil {
		return err
	}
	if err := purgeRemoved(tx); err != nil { // the bot may have been the last of a removed machine
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.botsChanged() // its site (if any) is gone
	return nil
}

// ---- env ----

func (s *Store) GetEnv(botID string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM bot_env WHERE bot_id=?`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		plain, err := s.box.Open(v)
		if err != nil {
			return nil, fmt.Errorf("variável %s: %w", k, err)
		}
		out[k] = string(plain)
	}
	return out, rows.Err()
}

func (s *Store) SetEnv(botID string, env map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_env WHERE bot_id=?`, botID); err != nil {
		return err
	}
	for k, v := range env {
		if _, err := tx.Exec(`INSERT INTO bot_env(bot_id, key, value) VALUES (?,?,?)`, botID, k, s.box.Seal([]byte(v))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- settings ----

func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// ---- sessions ----

func (s *Store) CreateSession(tokenHash string, expires time.Time) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO sessions(token_hash, expires_at) VALUES (?,?)`, tokenHash, ts(expires))
	return err
}

func (s *Store) SessionValid(tokenHash string, now time.Time) (bool, error) {
	var exp int64
	err := s.db.QueryRow(`SELECT expires_at FROM sessions WHERE token_hash=?`, tokenHash).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return exp > ts(now), nil
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

func (s *Store) DeleteAllSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions`)
	return err
}

// DeleteExpiredSessions removes sessions that are no longer valid at now and returns how many.
func (s *Store) DeleteExpiredSessions(now time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, ts(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
