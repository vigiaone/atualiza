package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestWatchLookupsInParallel: JSON sources are read watchLookups at a time and the items keep
// the entries' order, so monitors pointing at a slow server cannot hold a round for long.
func TestWatchLookupsInParallel(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Write([]byte(`{"v":"1.` + strings.TrimPrefix(r.URL.Path, "/") + `"}`))
	}))
	defer slow.Close()
	var ws []Watch
	for i := 0; i < 16; i++ {
		ws = append(ws, Watch{Name: "m" + strconv.Itoa(i), Current: "json:" + slow.URL + "/" + strconv.Itoa(i) + "#v"})
	}
	start := time.Now()
	items, notes := watchItems(context.Background(), ws, slow.Client(), "test")
	if d := time.Since(start); d > 2*time.Second { // one at a time: 4.8 s
		t.Errorf("16 slow lookups took %v", d)
	}
	if len(items) != 16 || len(notes) != 0 {
		t.Fatalf("items %d notes %v", len(items), notes)
	}
	for i, it := range items {
		if it.Where != "m"+strconv.Itoa(i) || it.Tag != "1."+strconv.Itoa(i) {
			t.Errorf("item %d: %s %s", i, it.Where, it.Tag)
		}
	}
}

// TestWebWatchNoteHidesAddress: the note of a monitor set on the page says why, never the
// address it resolved to (notes reach every viewer).
func TestWebWatchNoteHidesAddress(t *testing.T) {
	ws := []Watch{{Name: "web", Current: "json:http://127.0.0.1:1/x#v", Web: true},
		{Name: "file", Current: "json:http://127.0.0.1:1/x#v"}}
	_, notes := watchItems(context.Background(), ws, http.DefaultClient, "test")
	if len(notes) != 2 || strings.Contains(notes[0], "127.0.0.1") {
		t.Errorf("web note shows the address: %v", notes)
	}
	if !strings.Contains(notes[1], "127.0.0.1") {
		t.Errorf("a file monitor keeps the full error for the operator: %v", notes)
	}
}
