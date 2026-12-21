package main

import (
	"os"
	"testing"

	"gitlab.gutocarvalho.net/open/base/goweb/pgkit/pgtest"
)

// testDir is the data directory of a test. With GOWEB_TEST_BACKEND=postgres the test's database
// is also a throwaway PostgreSQL one (ATUALIZA_DB), the same for every store the test opens, so
// the same tests run on both databases (CI runs both).
func testDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if os.Getenv(pgtest.BackendEnv) == "postgres" && !isDSN(os.Getenv("ATUALIZA_DB")) {
		if os.Getenv(pgtest.Env) == "" {
			t.Fatalf("%s=postgres needs %s", pgtest.BackendEnv, pgtest.Env)
		}
		t.Setenv("ATUALIZA_DB", pgtest.DSN(t))
	}
	return dir
}
