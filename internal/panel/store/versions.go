package store

import (
	"database/sql"
	"errors"
	"time"
)

// MaxVersions is how many uploaded zips the panel keeps per bot.
const MaxVersions = 3

// Version is one stored zip of a bot; one version per bot is current, or none while its code
// is a restored backup that matches no kept version (MarkCodeRestored).
type Version struct {
	ID, BotID string
	CreatedAt time.Time
	Size      int64
	FileCount int
	Current   bool
}

const versionCols = `id, bot_id, created_at, size, file_count, current`

func scanVersion(r scanner) (Version, error) {
	var v Version
	var created int64
	var cur int
	if err := r.Scan(&v.ID, &v.BotID, &created, &v.Size, &v.FileCount, &cur); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Version{}, ErrNotFound
		}
		return Version{}, err
	}
	v.CreatedAt, v.Current = fromTS(created), cur != 0
	return v, nil
}

// AddVersion stores v (making it the bot's current version) and keeps only the newest
// MaxVersions; it returns the ids of the versions it dropped so the caller can delete their files.
func (s *Store) AddVersion(v Version) ([]string, error) {
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE bot_versions SET current=0 WHERE bot_id=?`, v.BotID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM bot_code_restores WHERE bot_id=?`, v.BotID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO bot_versions(`+versionCols+`) VALUES (?,?,?,?,?,1)`,
		v.ID, v.BotID, ts(v.CreatedAt), v.Size, v.FileCount); err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT id FROM bot_versions WHERE bot_id=? ORDER BY created_at DESC, rowid DESC`, v.BotID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// Keep the newest MaxVersions; the new version counts even if its timestamp sorts lower.
	keep := map[string]bool{v.ID: true}
	for _, id := range ids {
		if len(keep) >= MaxVersions {
			break
		}
		keep[id] = true
	}
	var removed []string
	for _, id := range ids {
		if !keep[id] {
			removed = append(removed, id)
		}
	}
	for _, id := range removed {
		if _, err := tx.Exec(`DELETE FROM bot_versions WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	return removed, tx.Commit()
}

// ListVersions returns the bot's versions, newest first.
func (s *Store) ListVersions(botID string) ([]Version, error) {
	rows, err := s.db.Query(`SELECT `+versionCols+` FROM bot_versions WHERE bot_id=? ORDER BY created_at DESC, rowid DESC`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetVersion returns one version of a bot.
func (s *Store) GetVersion(botID, versionID string) (Version, error) {
	return scanVersion(s.db.QueryRow(`SELECT `+versionCols+` FROM bot_versions WHERE bot_id=? AND id=?`, botID, versionID))
}

// SetCurrentVersion makes versionID the bot's current version (ErrNotFound if it is not the bot's).
func (s *Store) SetCurrentVersion(botID, versionID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM bot_versions WHERE bot_id=? AND id=?`, botID, versionID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`UPDATE bot_versions SET current=(id=?) WHERE bot_id=?`, versionID, botID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bot_code_restores WHERE bot_id=?`, botID); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkCodeRestored records that the bot's code is now a backup's (made at backupAt) that
// matches none of the kept versions: no version is current until the next upload or rollback.
func (s *Store) MarkCodeRestored(botID string, backupAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE bot_versions SET current=0 WHERE bot_id=?`, botID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO bot_code_restores(bot_id, backup_at) VALUES (?,?)
		ON CONFLICT(bot_id) DO UPDATE SET backup_at=excluded.backup_at`, botID, ts(backupAt)); err != nil {
		return err
	}
	return tx.Commit()
}

// CodeRestoredAt returns when the backup the bot's code was restored from was made, if its
// code is such a backup's (MarkCodeRestored); ok is false otherwise.
func (s *Store) CodeRestoredAt(botID string) (at time.Time, ok bool, err error) {
	var v int64
	err = s.db.QueryRow(`SELECT backup_at FROM bot_code_restores WHERE bot_id=?`, botID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return fromTS(v), true, nil
}

// CurrentVersion returns the bot's current version (ErrNotFound if it has none).
func (s *Store) CurrentVersion(botID string) (Version, error) {
	return scanVersion(s.db.QueryRow(`SELECT `+versionCols+` FROM bot_versions WHERE bot_id=? AND current=1`, botID))
}
