// Package audit provides structured audit logging of every MCP call to SQLite.
package audit

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	_ "modernc.org/sqlite"
)

// Entry represents a single audited MCP call.
type Entry struct {
	RequestID  string
	UserID     string
	Method     string
	Upstream   string
	Path       string
	StatusCode int
	LatencyMS  int64
	ErrMsg     string
}

// Logger writes audit entries to SQLite.
type Logger struct {
	db *sql.DB
}

// New opens (or creates) the SQLite database at path and returns a Logger.
func New(path string) (*Logger, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	l := &Logger{db: db}
	if err := l.migrate(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Logger) migrate() error {
	_, err := l.db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=5000;
		CREATE TABLE IF NOT EXISTS audit_log (
			id          INTEGER  PRIMARY KEY AUTOINCREMENT,
			timestamp   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			request_id  TEXT     NOT NULL DEFAULT '',
			user_id     TEXT     NOT NULL DEFAULT '',
			method      TEXT     NOT NULL DEFAULT '',
			upstream    TEXT     NOT NULL DEFAULT '',
			path        TEXT     NOT NULL DEFAULT '',
			status_code INTEGER  NOT NULL DEFAULT 0,
			latency_ms  INTEGER  NOT NULL DEFAULT 0,
			error       TEXT     NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_audit_user_id   ON audit_log(user_id);
		CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON audit_log(timestamp);
	`)
	if err != nil {
		return fmt.Errorf("audit migrate: %w", err)
	}
	return nil
}

// Log writes e to the audit table asynchronously.  Errors are logged but not
// returned – audit failures must not break request processing.
func (l *Logger) Log(e Entry) {
	go func() {
		_, err := l.db.Exec(`
			INSERT INTO audit_log
				(request_id, user_id, method, upstream, path, status_code, latency_ms, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			e.RequestID, e.UserID, e.Method, e.Upstream, e.Path,
			e.StatusCode, e.LatencyMS, e.ErrMsg,
		)
		if err != nil {
			slog.Error("audit log write failed", "error", err)
		}
	}()
}

// RecentCalls returns the n most recent audit entries.
func (l *Logger) RecentCalls(n int) ([]RecentEntry, error) {
	rows, err := l.db.Query(`
		SELECT timestamp, request_id, user_id, method, upstream, status_code, latency_ms, error
		FROM audit_log
		ORDER BY id DESC
		LIMIT ?`, n)
	if err != nil {
		return nil, fmt.Errorf("query recent calls: %w", err)
	}
	defer rows.Close()

	var entries []RecentEntry
	for rows.Next() {
		var e RecentEntry
		var ts string
		if err := rows.Scan(&ts, &e.RequestID, &e.UserID, &e.Method, &e.Upstream,
			&e.StatusCode, &e.LatencyMS, &e.ErrMsg); err != nil {
			return nil, err
		}
		e.Timestamp, _ = time.Parse("2006-01-02 15:04:05", ts)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// RecentEntry is the read model for recent audit calls.
type RecentEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	RequestID  string    `json:"request_id"`
	UserID     string    `json:"user_id"`
	Method     string    `json:"method"`
	Upstream   string    `json:"upstream"`
	StatusCode int       `json:"status_code"`
	LatencyMS  int64     `json:"latency_ms"`
	ErrMsg     string    `json:"error,omitempty"`
}

// Close releases the database connection.
func (l *Logger) Close() error {
	return l.db.Close()
}
