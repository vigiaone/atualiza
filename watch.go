package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Watch is software that doesn't run as a container image we can see (a package
// on a VM, an appliance, the GitLab omnibus...). Watch file, one per line:
//
//	# name     current                                          kind    target
//	peertube   json:https://tube.example/api/v1/config#serverVersion  github  Chocobozzz/PeerTube
//	pmg        8.2.1                                            gitlab  https://git.example|pmg/pmg
//
// current is either the version itself (update the line when you upgrade) or
// json:<url>#<field.path>, read on every round. kind/target as in the rules file
// (github, hub, gitea, gitlab, helm).
type Watch struct {
	Name, Current, Kind, Target string
	Web                         bool // added on the page (looked up without host tokens)
}

func parseWatch(rd io.Reader) ([]Watch, error) {
	var out []Watch
	sc := bufio.NewScanner(rd)
	for n := 1; sc.Scan(); n++ {
		// "#" also separates a JSON field (json:url#field), so a comment is a
		// line starting with "#" or a " #" after the fields
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("watch line %d: name current kind target", n)
		}
		w := Watch{Name: f[0], Current: f[1], Kind: f[2], Target: f[3]}
		switch w.Kind {
		case "github", "hub":
		case "gitea", "gitlab", "helm":
			if !strings.Contains(w.Target, "|") {
				return nil, fmt.Errorf("watch line %d: %s target is base-url|owner/repo (helm: repo-url|chart)", n, w.Kind)
			}
		default:
			return nil, fmt.Errorf("watch line %d: unknown kind %q", n, w.Kind)
		}
		if strings.HasPrefix(w.Current, "json:") && !strings.Contains(w.Current, "#") {
			return nil, fmt.Errorf("watch line %d: json:<url>#<field>", n)
		}
		out = append(out, w)
	}
	return out, sc.Err()
}

// current version of a watch entry: literal, or read from a JSON endpoint.
func (w Watch) current(ctx context.Context, hc *http.Client, ua string) (string, error) {
	spec, ok := strings.CutPrefix(w.Current, "json:")
	if !ok {
		return w.Current, nil
	}
	u, field, _ := strings.Cut(spec, "#")
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var v any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v); err != nil {
		return "", err
	}
	for _, k := range strings.Split(field, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return "", fmt.Errorf("no field %q", field)
		}
		v = m[k]
	}
	s, ok := v.(string)
	if !ok || !tagCharsRE.MatchString(s) {
		return "", fmt.Errorf("field %q is not a version", field)
	}
	return s, nil
}

// watchLookups is how many JSON version sources are read at once.
const watchLookups = 8

// watchItems: one item per entry, in the entries' order; entries whose current version can't
// be read become notes. The JSON sources are read watchLookups at a time.
func watchItems(ctx context.Context, ws []Watch, hc *http.Client, ua string) (items []Item, notes []string) {
	type result struct {
		cur string
		err error
	}
	res := make([]result, len(ws))
	sem := make(chan struct{}, watchLookups)
	var wg sync.WaitGroup
	for i, w := range ws {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cur, err := w.current(ctx, hc, ua)
			res[i] = result{cur, err}
		}()
	}
	wg.Wait()
	for i, w := range ws {
		cur, err := res[i].cur, res[i].err
		if err != nil {
			// never the URL: it may carry a token, and notes reach the report and the DMs
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			msg := err.Error()
			if w.Web { // set on the page or the API: no internal address or resolver in the notes
				msg = shortErr(err)
			}
			notes = append(notes, "watch "+w.Name+": "+msg)
			continue
		}
		src := "watch"
		if w.Web {
			src = "web"
		}
		items = append(items, Item{Source: src, Where: w.Name, Image: w.Name, Tag: cur,
			watch: &Rule{Pattern: w.Name, Kind: w.Kind, Target: w.Target, Web: w.Web}})
	}
	return items, notes
}

// checkWatch: versions of installed software often carry extras ("4.7.5+ours",
// "8.2-1"): compare the plain version first, then by base version.
func (u *Upstream) checkWatch(ctx context.Context, r Rule, cur string) Verdict {
	if r.Web {
		ctx = withoutHostTokens(ctx)
	}
	tags, err := u.Tags(ctx, r.Kind, r.Target)
	if err != nil {
		return Verdict{Status: StUnknown}
	}
	if v := classify(cur, tags); v.Status != StUnknown {
		return v
	}
	v := classifyCustom(cur, tags)
	switch v.Status {
	case StCustomBehind:
		v.Status = StBehind
	case StCustom:
		if v.Latest == "?" {
			return Verdict{Status: StUnknown}
		}
		v.Status = StOK
	}
	return v
}
