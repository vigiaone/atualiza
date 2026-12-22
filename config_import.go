package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// configCommand: atualiza config import -rules R -watch W -targets T > atualiza.yaml writes the
// three text files as one YAML file (decision 0003), their comments kept: a comment line stays a
// YAML comment above the entry, a comment at the end of a line becomes the entry's note.
// atualiza config check <file> reads a YAML file as the worker would.
func configCommand(args []string, out, errw io.Writer) int {
	usage := func() int {
		fmt.Fprintln(errw, "usage: atualiza config import [-rules FILE] [-watch FILE] [-targets FILE] > atualiza.yaml\n       atualiza config check <atualiza.yaml>")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "check":
		if len(args) != 2 {
			return usage()
		}
		b, err := os.ReadFile(filepath.Clean(args[1])) // #nosec G304 G703 -- the operator's own argument on the command line
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		f, err := ParseConfigFile(args[1], b)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		fmt.Fprintf(out, "%s: ok (%s)\n", args[1], f.summary())
		return 0
	case "import":
		paths := map[string]string{}
		rest := args[1:]
		for len(rest) > 0 {
			if len(rest) < 2 {
				return usage()
			}
			k := strings.TrimLeft(rest[0], "-")
			if k != "rules" && k != "watch" && k != "targets" {
				return usage()
			}
			paths[k], rest = rest[1], rest[2:]
		}
		if len(paths) == 0 {
			return usage()
		}
		y, err := importConfig(paths["rules"], paths["watch"], paths["targets"])
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		// what comes out must read back the same as what went in
		got, err := ParseConfigFile("atualiza.yaml", []byte(y))
		if err != nil {
			fmt.Fprintln(errw, "the YAML written does not read back:", err)
			return 1
		}
		want, err := loadTextFiles(paths["rules"], paths["watch"], paths["targets"])
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		if msg := sameFiles(want, got); msg != "" {
			fmt.Fprintln(errw, "the YAML written differs from the files:", msg)
			return 1
		}
		fmt.Fprint(out, y)
		return 0
	}
	return usage()
}

// sameFiles: "" when both hold the same lists, else what differs first.
func sameFiles(a, b *Files) string {
	if fmt.Sprint(a.Rules) != fmt.Sprint(b.Rules) {
		return "rules"
	}
	if fmt.Sprint(a.Watches) != fmt.Sprint(b.Watches) {
		return "watch"
	}
	if fmt.Sprint(a.Targets) != fmt.Sprint(b.Targets) {
		return "targets"
	}
	if fmt.Sprint(a.Skips) != fmt.Sprint(b.Skips) {
		return "skip"
	}
	return ""
}

// srcLine is one line of a text file: an entry's words and its end-of-line comment, or a
// comment line, or a blank one.
type srcLine struct {
	words   []string
	note    string
	comment string // a whole-line comment, without "# "
	blank   bool
}

func readSrc(path string, watch bool) ([]srcLine, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 G703 -- path from the operator's command line
	if err != nil {
		return nil, err
	}
	var out []srcLine
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			out = append(out, srcLine{blank: true})
		case strings.HasPrefix(t, "#"):
			out = append(out, srcLine{comment: strings.TrimSpace(strings.TrimPrefix(t, "#"))})
		default:
			sep := "#"
			if watch {
				sep = " #" // json:<url>#<field> holds a "#"
			}
			body, note, _ := strings.Cut(l, sep)
			out = append(out, srcLine{words: strings.Fields(body), note: strings.TrimSpace(note)})
		}
	}
	return out, nil
}

func q(s string) string {
	b, err := yaml.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%q", s)
	}
	return strings.TrimSuffix(string(b), "\n")
}

// section writes one list. entry turns a line's words into the item's fields, in order.
func section(out *strings.Builder, name string, lines []srcLine, entry func([]string) [][2]string) {
	var w strings.Builder
	n := 0
	for _, l := range lines {
		switch {
		case l.blank:
			w.WriteString("\n")
		case l.words == nil:
			comment(&w, l.comment)
		default:
			for i, kv := range entry(l.words) {
				lead := "    "
				if i == 0 {
					lead = "  - "
				}
				fmt.Fprintf(&w, "%s%s: %s\n", lead, kv[0], q(kv[1]))
			}
			if l.note != "" {
				fmt.Fprintf(&w, "    note: %s\n", q(l.note))
			}
			n++
		}
	}
	closeSection(out, name, w.String(), n)
}

func comment(w *strings.Builder, c string) {
	if c == "" {
		w.WriteString("  #\n")
	} else {
		fmt.Fprintf(w, "  # %s\n", c)
	}
}

// closeSection writes "name:" and its body; an empty list reads "name: []" (its comments kept).
func closeSection(out *strings.Builder, name, body string, n int) {
	if n == 0 {
		fmt.Fprintf(out, "%s: []\n%s\n", name, body)
		return
	}
	fmt.Fprintf(out, "%s:\n%s\n", name, body)
}

// importConfig writes the YAML of the three files (each may be empty).
func importConfig(rulesPath, watchPath, targetsPath string) (string, error) {
	rules, err := readSrc(rulesPath, false)
	if err != nil {
		return "", err
	}
	watch, err := readSrc(watchPath, true)
	if err != nil {
		return "", err
	}
	targets, err := readSrc(targetsPath, false)
	if err != nil {
		return "", err
	}
	// the targets file mixes targets and skip lines: each comment goes with the entry below it
	var tLines, sLines []srcLine
	var pending []srcLine
	for _, l := range targets {
		if l.words == nil {
			pending = append(pending, l)
			continue
		}
		if l.words[0] == "skip" {
			sLines = append(append(sLines, pending...), l)
		} else {
			tLines = append(append(tLines, pending...), l)
		}
		pending = nil
	}
	tLines = append(tLines, pending...)
	var w strings.Builder
	w.WriteString("# atualiza configuration (decision 0003): what the probe reaches, which containers to leave out,\n")
	w.WriteString("# where each image's releases are (the first rule that matches wins) and software outside\n")
	w.WriteString("# containers. No secrets here: tokens and keys stay in the environment.\n\n")
	section(&w, "targets", trimBlank(tLines), func(f []string) [][2]string {
		kv := [][2]string{{"name", f[0]}}
		if len(f) > 1 {
			kv = append(kv, [2]string{"address", f[1]})
		}
		if len(f) > 2 {
			kv = append(kv, [2]string{"user", f[2]})
		}
		return kv
	})
	sectionSkip(&w, trimBlank(sLines))
	section(&w, "rules", trimBlank(rules), func(f []string) [][2]string {
		kv := [][2]string{{"pattern", f[0]}}
		if len(f) > 1 {
			kv = append(kv, [2]string{"kind", f[1]})
		}
		switch {
		case len(f) == 3:
			kv = append(kv, [2]string{"target", f[2]})
		case len(f) == 4:
			kv = append(kv, [2]string{"build", f[2]}, [2]string{"target", f[3]})
		}
		return kv
	})
	section(&w, "watch", trimBlank(watch), func(f []string) [][2]string {
		names := []string{"name", "current", "kind", "target"}
		var kv [][2]string
		for i, v := range f {
			if i < len(names) {
				kv = append(kv, [2]string{names[i], v})
			}
		}
		return kv
	})
	return strings.TrimRight(w.String(), "\n") + "\n", nil
}

// sectionSkip writes the skip lines: "skip where [glob ...]".
func sectionSkip(out *strings.Builder, lines []srcLine) {
	var w strings.Builder
	n := 0
	for _, l := range lines {
		switch {
		case l.blank:
			w.WriteString("\n")
		case l.words == nil:
			comment(&w, l.comment)
		default:
			where := ""
			if len(l.words) > 1 {
				where = l.words[1]
			}
			fmt.Fprintf(&w, "  - where: %s\n", q(where))
			if len(l.words) > 2 {
				w.WriteString("    containers:\n")
				for _, g := range l.words[2:] {
					fmt.Fprintf(&w, "      - %s\n", q(g))
				}
			}
			if l.note != "" {
				fmt.Fprintf(&w, "    note: %s\n", q(l.note))
			}
			n++
		}
	}
	closeSection(out, "skip", w.String(), n)
}

// trimBlank drops blank lines at both ends (the sections have their own).
func trimBlank(ls []srcLine) []srcLine {
	for len(ls) > 0 && ls[0].blank {
		ls = ls[1:]
	}
	for len(ls) > 0 && ls[len(ls)-1].blank {
		ls = ls[:len(ls)-1]
	}
	return ls
}
