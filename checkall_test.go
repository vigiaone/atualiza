package main

import (
	"context"
	"fmt"
	"testing"
)

// The same image:tag in several places gets one lookup and the same verdict everywhere. A
// custom rule answers at once, so the first lookup often finishes before the loop reaches the
// image's next place: that place must not wipe it (in 0.12.0 and before, it left an empty
// status on some rows, at random).
func TestCheckAllSameImageTwice(t *testing.T) {
	rules, err := parseRulesString("registry.example/* custom\n")
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 20; round++ {
		var items []Item
		for i := 0; i < 50; i++ {
			img := fmt.Sprintf("registry.example/app%d", i)
			items = append(items, Item{Image: img, Tag: "1.0", Where: "a"}, Item{Image: img, Tag: "1.0", Where: "b"})
		}
		checkAll(context.Background(), &Upstream{}, rules, items)
		for _, it := range items {
			if it.Verdict.Status != StCustom {
				t.Fatalf("round %d: %s at %s: status %q, want %q", round, it.Image, it.Where, it.Verdict.Status, StCustom)
			}
		}
	}
}
