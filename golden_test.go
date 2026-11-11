package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestMastodonGolden pins what the bot posts (decoded text, visibility, the thread), for
// the news and the report, short enough to make a thread. Moving the sending onto
// notification channels must not change a post. The first run writes the file.
func TestMastodonGolden(t *testing.T) {
	w := newWorld(t)
	upstreamBases = func(u *Upstream) { u.Hub, u.GitHub = w.srv.URL, w.srv.URL }
	defer func() { upstreamBases = nil }()
	c := worldConfig(w, t.TempDir())
	c.noReport, c.maxChars = true, 200
	st, err := storeFor(c, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := run(ctx, c, st, roundOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, c, st, roundOpts{forceReport: true}); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "testdata/mastodon-posts.golden", postsDump(w))
}

func postsDump(w *fakeWorld) string {
	var b strings.Builder
	for _, p := range w.posts {
		b.WriteString("visibility=" + p.Get("visibility") + " reply_to=" + p.Get("in_reply_to_id") + "\n" + p.Get("status") + "\n---\n")
	}
	return b.String()
}

func checkGolden(t *testing.T, file, got string) {
	t.Helper()
	want, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Skip("golden written; run again")
	}
	if string(want) != got {
		t.Fatalf("posts changed:\n%s", got)
	}
}
