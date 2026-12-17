package store

import "time"

// AddTombstone records that the copy of botID on nodeID must be deleted when that machine
// next connects (it left the machine while the panel could not tell it). added is false when
// it was already recorded.
func (s *Store) AddTombstone(botID, nodeID string) (added bool, err error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO bot_tombstones(bot_id, node_id, created_at) VALUES (?,?,?)`,
		botID, nodeID, ts(time.Now()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListTombstones returns the ids of the bots whose copy on nodeID is waiting to be deleted,
// oldest first.
func (s *Store) ListTombstones(nodeID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT bot_id FROM bot_tombstones WHERE node_id=? ORDER BY created_at, rowid`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteTombstone forgets the pending deletion of botID on nodeID (done, or the bot lives
// there again). Deleting a missing one is a no-op.
func (s *Store) DeleteTombstone(botID, nodeID string) error {
	_, err := s.db.Exec(`DELETE FROM bot_tombstones WHERE bot_id=? AND node_id=?`, botID, nodeID)
	return err
}
