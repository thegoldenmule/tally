package db

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/thegoldenmule/tally/internal/store/migrations"
)

func TestAttendedTurnQueryPlans(t *testing.T) {
	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, query, bounds string }{
		{"day", earlierAttendedPrompt, "(started_at>? AND started_at<?)"},
		{"session", attendedTurnSpans, "(session_id=? AND ended_at>?)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id, parent, unused int
			var detail string
			err := conn.QueryRow("EXPLAIN QUERY PLAN "+tc.query, "a", "b", "c").Scan(&id, &parent, &unused, &detail)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(detail)
			if !strings.HasPrefix(detail, "SEARCH turns USING ") || !strings.Contains(detail, tc.bounds) {
				t.Errorf("expected an index range search on %s", tc.bounds)
			}
		})
	}
}
