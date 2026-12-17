package agent

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/url"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver
)

// sqliteHeader starts every SQLite database file. Databases are detected by it, never by
// their extension.
var sqliteHeader = []byte("SQLite format 3\x00")

// hasSQLiteHeader reports whether r starts with the SQLite header.
func hasSQLiteHeader(r io.ReaderAt) bool {
	b := make([]byte, len(sqliteHeader))
	n, _ := r.ReadAt(b, 0)
	return n == len(b) && bytes.Equal(b, sqliteHeader)
}

// snapshotSQLite writes a transactionally consistent copy of the database at src to dst
// (which must not exist or be empty) with VACUUM INTO. src is opened read-only and may be in use: a
// writer holding it open, in WAL or rollback mode, is waited for (busy_timeout) and never
// blocked for longer than the copy's read transaction.
func snapshotSQLite(ctx context.Context, src, dst string) error {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(src)+"?"+q.Encode())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", dst)
	return err
}
