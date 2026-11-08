package main

import (
	"testing"

	"gitlab.gutocarvalho.net/open/bolha/atualiza/internal/relnotes"
)

// Every VERSION needs its CHANGELOG.md entry.
func TestChangelogHasVersion(t *testing.T) {
	if err := relnotes.Check(changelog, versionFile); err != nil {
		t.Fatal(err)
	}
}
