package main

import (
	"regexp"
	"strconv"
	"strings"
)

// Status of one running image against its upstream.
const (
	StOK           = "OK"            // on the newest stable of its line
	StBehind       = "BEHIND"        // a newer stable exists
	StFloating     = "FLOATING"      // moving tag (34-apache, 11.11): pin it
	StLatest       = "LATEST"        // :latest
	StDigest       = "DIGEST"        // pinned by @sha256 only
	StLatestOnly   = "LATEST-ONLY"   // upstream only publishes latest
	StCustom       = "CUSTOM"        // our own build, no known upstream
	StCustomBehind = "CUSTOM-BEHIND" // our own build of an upstream that moved on
	StLocal        = "LOCAL"         // built on the host, no public repository
	StUnknown      = "?"             // upstream not resolved
)

// actionable: the statuses worth telling someone about.
func actionable(st string) bool {
	switch st {
	case StBehind, StCustomBehind, StFloating, StLatest:
		return true
	}
	return false
}

// preRE marks tags that are not a stable release of the app itself.
var preRE = regexp.MustCompile(`(?i)(rc|beta|alpha|dev|nightly|pre|test|snapshot|edge|main|master|latest|unstable|canary|debug|sha-|windows|arm64|amd64|arm-)`)

var tagRE = regexp.MustCompile(`^([a-zA-Z_-]*?)(\d+(?:\.\d+)*)(.*)$`)

// minioRE: MinIO's and Silo's releases, named after the moment they were made
// ("RELEASE.2026-12-07T07-00-00Z", with a variant after it: "-distroless")
var minioRE = regexp.MustCompile(`^RELEASE\.(\d{4})-(\d{2})-(\d{2})T(\d{2})-(\d{2})-(\d{2})Z(.*)$`)

// a build or revision: "-3", and the "+rke2r1" and "+k3s1" of Rancher's Kubernetes releases
var buildRE = regexp.MustCompile(`^(?:-|\+rke2r|\+k3s)(\d+)$`)

// underscoreRE: a name, then a version with "_" between its numbers (at least two)
var underscoreRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z-]*_(\d+(?:_\d+)+)$`)

// tag is a parsed version tag: "version-2026.5.1" -> {"", [2026 5 1], ""};
// "34-apache" -> {"", [34], "-apache"}.
type tag struct {
	pre   string
	nums  []int
	suf   string
	build bool // the last component is a build/revision suffix ("-3", "+rke2r1")
}

func parseTag(s string) (tag, bool) {
	if m := minioRE.FindStringSubmatch(s); m != nil {
		return tag{nums: splitNums(strings.Join(m[1:7], ".")), suf: m[7]}, true
	}
	m := tagRE.FindStringSubmatch(s)
	if m == nil {
		return tag{}, false
	}
	pre, numStr, rest := m[1], m[2], m[3]
	// underscores as the version separator ("pgbouncer_1_26_2"): the name is a release
	// prefix like "v" and the numbers are the version, 1.26.2
	if u := underscoreRE.FindStringSubmatch(s); u != nil {
		pre, numStr, rest = "", strings.ReplaceAll(u[1], "_", "."), ""
	}
	switch strings.ToLower(pre) {
	case "v", "version-", "release-", "r":
		pre = ""
	}
	nums := splitNums(numStr)
	suf := rest
	// a numeric build/revision counts as one more component: 11146-1, 11.6-0
	build := false
	if b := buildRE.FindStringSubmatch(suf); b != nil {
		n, _ := strconv.Atoi(b[1])
		nums, suf, build = append(nums, n), "", true
	}
	return tag{pre, nums, suf, build}, true
}

func splitNums(s string) []int {
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out
}

// cmpNums orders like Python tuples: element by element, a prefix comes first.
func cmpNums(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

func pad(n []int, w int) []int {
	out := make([]int, w)
	copy(out, n)
	return out
}

func hasPrefix(n, p []int) bool {
	if len(n) < len(p) {
		return false
	}
	return cmpNums(n[:len(p)], p) == 0
}

// level of a jump: major, minor or patch (components past the third count as patch).
func level(cur, next []int) string {
	for i, name := range []string{"major", "minor", "patch"} {
		a, b := at(cur, i), at(next, i)
		if a != b {
			if b > a {
				return name
			}
			return "downgrade?"
		}
	}
	if cmpNums(next, cur) != 0 {
		return "patch"
	}
	return ""
}

func at(n []int, i int) int {
	if i < len(n) {
		return n[i]
	}
	return 0
}

type cand struct {
	nums []int
	tag  string
}

// candidates: stable tags with the same prefix and suffix as the current one.
func candidates(cur tag, curOK bool, tags []string) []cand {
	var out []cand
	for _, t := range tags {
		if preRE.MatchString(t) {
			continue
		}
		p, ok := parseTag(t)
		if !ok {
			continue
		}
		if curOK && (p.pre != cur.pre || p.suf != cur.suf) {
			continue
		}
		// a lone build number among semver tags (freshrss publishes "9536" next to
		// "1.30.4"): not a version of the same line
		if curOK && len(cur.nums) >= 2 && cur.nums[0] < 1000 && len(p.nums) == 1 && p.nums[0] >= 1000 {
			continue
		}
		out = append(out, cand{p.nums, t})
	}
	return out
}

// newestStable: first stable tag with at least two components, in upstream order
// (Docker Hub: last updated first; GitHub: newest release first).
func newestStable(tags []string) string {
	for _, t := range tags {
		if p, ok := parseTag(t); ok && !preRE.MatchString(t) && len(p.nums) >= 2 {
			return t
		}
	}
	return ""
}

// Verdict of one image.
type Verdict struct {
	Status string `json:"status"`
	Latest string `json:"latest,omitempty"`
	Level  string `json:"level,omitempty"`
	Pin    string `json:"pin,omitempty"` // for FLOATING: the full tag to pin
}

// classify a running tag against the upstream tags.
func classify(cur string, tags []string) Verdict {
	if len(tags) == 0 {
		return Verdict{Status: StUnknown}
	}
	switch cur {
	case "latest":
		return Verdict{Status: StLatest, Latest: newestStable(tags)}
	case "@digest":
		return Verdict{Status: StDigest, Latest: newestStable(tags)}
	}
	c, ok := parseTag(cur)
	cands := candidates(c, ok, tags)
	if !ok || len(cands) == 0 {
		return Verdict{Status: StUnknown, Latest: "?"}
	}
	n := len(c.nums)
	// moving tag: longer tags that start with it exist (34 -> 34.0.x; 11.11 -> 11.11.1)
	var ext []cand
	maxlen := 0
	for _, x := range cands {
		if len(x.nums) > n && hasPrefix(x.nums, c.nums) {
			ext = append(ext, x)
		}
		if len(x.nums) > maxlen {
			maxlen = len(x.nums)
		}
	}
	if len(ext) > 0 {
		var top, pin *cand
		for i := range cands {
			if len(cands[i].nums) == maxlen && (top == nil || cmpNums(cands[i].nums, top.nums) > 0) {
				top = &cands[i]
			}
		}
		for i := range ext {
			if pin == nil || cmpNums(ext[i].nums, pin.nums) > 0 {
				pin = &ext[i]
			}
		}
		lv := level(c.nums, top.nums[:min(n, len(top.nums))])
		if lv == "" {
			lv = "pin"
		}
		return Verdict{Status: StFloating, Latest: top.tag, Level: lv, Pin: pin.tag}
	}
	// compare zero-padded: (11248,) > (11146, 2); the build counts last
	width := n
	for _, x := range cands {
		width = max(width, len(x.nums))
	}
	top := cands[0]
	for _, x := range cands[1:] {
		if cmpNums(pad(x.nums, width), pad(top.nums, width)) > 0 {
			top = x
		}
	}
	if cmpNums(pad(top.nums, width), pad(c.nums, width)) > 0 {
		// the newest is a moving tag ("12.1") and its full version exists ("12.1.0"):
		// suggest the full one
		if f := full(top, cands); len(f.nums) > 0 {
			top = f
		}
		lv := level(c.nums, top.nums)
		// same release, newer build/revision (stable-11248-2 -> stable-11248-3): a patch
		if c.build && len(top.nums) == len(c.nums) && hasPrefix(top.nums, c.nums[:len(c.nums)-1]) {
			lv = "patch"
		}
		return Verdict{Status: StBehind, Latest: top.tag, Level: lv}
	}
	return Verdict{Status: StOK, Latest: top.tag}
}

// full: the highest tag that extends top ("12.1" -> "12.1.3"), or nothing.
func full(top cand, cands []cand) cand {
	var best cand
	for _, x := range cands {
		if len(x.nums) > len(top.nums) && hasPrefix(x.nums, top.nums) &&
			(best.nums == nil || cmpNums(x.nums, best.nums) > 0) {
			best = x
		}
	}
	return best
}

var dateRE = regexp.MustCompile(`^v?(\d{4})[.-]?(\d{2})[.-]?(\d{2})`)
var semRE = regexp.MustCompile(`^v?(\d+(?:\.\d+)+)`)

// baseVersion of our own builds: "0.17.3-bolha-prod-2" -> [0 17 3];
// "20260118-01" and "2026.10.09.febb38d" -> the date [2026 1 18].
func baseVersion(s string) []int {
	if m := dateRE.FindStringSubmatchIndex(s); m != nil {
		end := m[1]
		if end >= len(s) || s[end] < '0' || s[end] > '9' {
			sub := dateRE.FindStringSubmatch(s)
			return splitNums(sub[1] + "." + sub[2] + "." + sub[3])
		}
	}
	if m := semRE.FindStringSubmatch(s); m != nil {
		return splitNums(m[1])
	}
	return nil
}

// classifyCustom: our own build of a known upstream, compared by base version.
func classifyCustom(cur string, tags []string) Verdict {
	c := baseVersion(cur)
	var top *cand
	for _, t := range tags {
		b := baseVersion(t)
		if b == nil || preRE.MatchString(t) {
			continue
		}
		if top == nil || cmpNums(b, top.nums) > 0 {
			top = &cand{b, t}
		}
	}
	if c == nil || top == nil {
		return Verdict{Status: StCustom, Latest: "?"}
	}
	if (c[0] >= 1000) != (top.nums[0] >= 1000) { // date tag against semver: can't order them
		return Verdict{Status: StCustomBehind, Latest: top.tag, Level: "?"}
	}
	if cmpNums(top.nums, c) > 0 {
		return Verdict{Status: StCustomBehind, Latest: top.tag, Level: level(c, top.nums)}
	}
	return Verdict{Status: StCustom, Latest: top.tag}
}

// splitImage: "nginx:1.31" -> ("nginx", "1.31"); "x@sha256:.." -> ("x", "@digest");
// no tag -> "latest".
func splitImage(img string) (name, tg string) {
	bare, _, _ := strings.Cut(img, "@")
	i := strings.LastIndex(bare, ":")
	if i < 0 || strings.Contains(bare[i+1:], "/") {
		if strings.Contains(img, "@sha256:") {
			return bare, "@digest"
		}
		return bare, "latest"
	}
	return bare[:i], bare[i+1:]
}
