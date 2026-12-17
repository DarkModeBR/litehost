package store

import (
	"database/sql"
	"errors"
	"time"
)

// Backup kinds.
const (
	BackupAuto   = "auto"      // the daily backup
	BackupManual = "manual"    // "Fazer backup agora"
	BackupSafety = "seguranca" // taken before a restore
)

// Backup statuses.
const (
	BackupRunning  = "running"
	BackupOK       = "ok"
	BackupFailed   = "failed"
	BackupDeleting = "deleting" // removal pending until the holder machine comes back
)

// msgInterrupted is the error of a backup that was running when the panel stopped.
const msgInterrupted = "Interrompido: o painel reiniciou."

// Backup is one copy of a bot's files kept on another machine (NodeID, the holder).
type Backup struct {
	ID, BotID, NodeID string
	Kind, Status      string
	Size              int64
	VersionID         string // the bot's current code version when the backup was taken
	SameAccount       bool   // the holder is in the same cloud account as the bot's machine
	Error             string
	CreatedAt         time.Time
}

const backupCols = `id, bot_id, node_id, kind, status, size, version_id, same_account, error, created_at`

func scanBackup(r scanner) (Backup, error) {
	var b Backup
	var same int
	var created int64
	if err := r.Scan(&b.ID, &b.BotID, &b.NodeID, &b.Kind, &b.Status, &b.Size, &b.VersionID, &same, &b.Error, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Backup{}, ErrNotFound
		}
		return Backup{}, err
	}
	b.SameAccount, b.CreatedAt = same != 0, fromTS(created)
	return b, nil
}

// CreateBackup inserts b. An empty Status means running; a zero CreatedAt means now.
func (s *Store) CreateBackup(b Backup) error {
	if b.Status == "" {
		b.Status = BackupRunning
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO backups(`+backupCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.BotID, b.NodeID, b.Kind, b.Status, b.Size, b.VersionID, b2i(b.SameAccount), b.Error, ts(b.CreatedAt))
	return err
}

// FinishBackup ends a running backup: ok with its size when errMsg is empty, failed with
// errMsg otherwise. ErrNotFound if it is not (or no longer) running.
func (s *Store) FinishBackup(id string, size int64, errMsg string) error {
	if errMsg == "" {
		return checkAffected(s.db.Exec(`UPDATE backups SET status=?, size=?, error='' WHERE id=? AND status=?`,
			BackupOK, size, id, BackupRunning))
	}
	return checkAffected(s.db.Exec(`UPDATE backups SET status=?, size=0, error=? WHERE id=? AND status=?`,
		BackupFailed, errMsg, id, BackupRunning))
}

func (s *Store) queryBackups(q string, args ...any) ([]Backup, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListBackups returns a bot's backups, newest first.
func (s *Store) ListBackups(botID string) ([]Backup, error) {
	return s.queryBackups(`SELECT `+backupCols+` FROM backups WHERE bot_id=? ORDER BY created_at DESC, rowid DESC`, botID)
}

// ListBackupsOnNode returns the backups a machine holds (any bot), newest first.
func (s *Store) ListBackupsOnNode(nodeID string) ([]Backup, error) {
	return s.queryBackups(`SELECT `+backupCols+` FROM backups WHERE node_id=? ORDER BY created_at DESC, rowid DESC`, nodeID)
}

// GetBackup returns one backup.
func (s *Store) GetBackup(id string) (Backup, error) {
	return scanBackup(s.db.QueryRow(`SELECT `+backupCols+` FROM backups WHERE id=?`, id))
}

// MarkBackupDeleting records that the backup must be removed from its holder once it is online.
func (s *Store) MarkBackupDeleting(id string) error {
	return checkAffected(s.db.Exec(`UPDATE backups SET status=? WHERE id=?`, BackupDeleting, id))
}

// DeleteBackupRecord forgets a backup (its file is already gone, or never existed).
func (s *Store) DeleteBackupRecord(id string) error {
	return checkAffected(s.db.Exec(`DELETE FROM backups WHERE id=?`, id))
}

// FailRunningBackups marks every running backup failed (called when the panel starts: no
// transfer survives a restart) and returns how many there were.
func (s *Store) FailRunningBackups() (int64, error) {
	res, err := s.db.Exec(`UPDATE backups SET status=?, size=0, error=? WHERE status=?`, BackupFailed, msgInterrupted, BackupRunning)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
