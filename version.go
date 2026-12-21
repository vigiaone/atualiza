package main

import (
	_ "embed"
	"strings"

	"gitlab.gutocarvalho.net/open/vigia/atualiza/internal/relnotes"
)

// The version is X.Y.Z-BUILD. X.Y.Z comes from the VERSION file, and CI sets
// build to the pipeline number at link time.
//
//go:embed VERSION
var versionFile string

var build = "dev"

var version = strings.TrimSpace(versionFile) + "-" + build

// CHANGELOG.md is embedded so the release notes travel with the binary (and the
// phase 2 page can serve them); the test below keeps it in step with VERSION.
//
//go:embed CHANGELOG.md
var changelog string

var _ = relnotes.MustParse(changelog)
