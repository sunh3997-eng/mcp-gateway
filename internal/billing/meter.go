// Package billing tracks per-user MCP call counts and exposes usage stats.
package billing

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	_ "modernc.org/sqlite"
)

// Meter records call counts and provides usage queries.
type Meter struct {
	db *sql.DB
}

// New opens (or creates) the SQLite database at path and returns a Meter.
func New(path string) (*Meter, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	m := &Meter{db: db}
	if err := m.migrate(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Meter) migrate() error {
	_, err := m.db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=5000;
		CREATE TABLE IF NOT EXISTS usage (
			user_id    TEXT NOT NULL,
			date       TEXT NOT NULL,
			call_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (user_id, date)
		);
		CREATE INDEX IF NOT EXISTS idx_usage_date ON usage(date);
	`)
	if err != nil {
		return fmt.Errorf("billing migrate: %w", err)
	}
	return nil
}

// Record increments the call counter for userID on today's UTC date.
// It is called asynchronously so errors are only logged.
func (m *Meter) Record(userID string) {
	go func() {
		date := time.Now().UTC().Format("2006-01-02")
		_, err := m.db.Exec(`
			INSERT INTO usage (user_id, date, call_count)
			VALUES (?, ?, 1)
			ON CONFLICT(user_id, date) DO UPDATE SET call_count = call_count + 1`,
			userID, date,
		)
		if err != nil {
			slog.Error("billing: record failed", "user_id", userID, "error", err)
		}
	}()
}

// Stats holds the data returned by the /api/stats endpoint.
type Stats struct {
	TotalCalls int64       `json:"total_calls"`
	CallsToday int64       `json:"calls_today"`
	TopUsers   []UserStats `json:"top_users"`
}

// UserStats holds per-user usage metrics.
type UserStats struct {
	UserID     string `json:"user_id"`
	CallsToday int64  `json:"calls_today"`
	CallsTotal int64  `json:"calls_total"`
}

// GetStats queries aggregate usage metrics.
func (m *Meter) GetStats() (*Stats, error) {
	today := time.Now().UTC().Format("2006-01-02")

	var stats Stats

	row := m.db.QueryRow(`SELECT COALESCE(SUM(call_count), 0) FROM usage`)
	if err := row.Scan(&stats.TotalCalls); err != nil {
		return nil, fmt.Errorf("total calls: %w", err)
	}

	row = m.db.QueryRow(`SELECT COALESCE(SUM(call_count), 0) FROM usage WHERE date = ?`, today)
	if err := row.Scan(&stats.CallsToday); err != nil {
		return nil, fmt.Errorf("calls today: %w", err)
	}

	rows, err := m.db.Query(`
		SELECT
			u.user_id,
			COALESCE(SUM(CASE WHEN u.date = ? THEN u.call_count ELSE 0 END), 0) AS today,
			COALESCE(SUM(u.call_count), 0) AS total
		FROM usage u
		GROUP BY u.user_id
		ORDER BY today DESC, total DESC
		LIMIT 20`, today)
	if err != nil {
		return nil, fmt.Errorf("top users: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var u UserStats
		if err := rows.Scan(&u.UserID, &u.CallsToday, &u.CallsTotal); err != nil {
			return nil, err
		}
		stats.TopUsers = append(stats.TopUsers, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if stats.TopUsers == nil {
		stats.TopUsers = []UserStats{}
	}
	return &stats, nil
}

// Close releases the database connection.
func (m *Meter) Close() error {
	return m.db.Close()
}
