package mcpserver_test

import (
	"database/sql"
	"testing"
)

// breakPlans drops the plans table behind the server's back.
func breakPlans(t *testing.T, s *server) {
	t.Helper()
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("DROP TABLE items"); err != nil {
		t.Fatal(err)
	}
}
