package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

var texts = map[string]map[string]string{
	"en": {
		"news_one":   "1 new version to update to:",
		"news_many":  "%d new versions to update to:",
		"report":     "Report: %d new since the last one, %d images behind in all.",
		"report_ok":  "Report: everything is up to date.",
		"keeps_data": "stateful",
		"pin":        "moving tag, pin %s",
		"unreach":    "Could not check: %s",
		"part":       "(%d/%d)",
		"more":       "… and %d more. Full list: %s",
		"failed":     "⚠️ atualiza: the round of %s failed: %s",
		"test_msg":   "🔔 atualiza: test message for channel %q, asked for by %s. Nothing to do.",
	},
	"pt": {
		"news_one":   "1 versão nova para atualizar:",
		"news_many":  "%d versões novas para atualizar:",
		"report":     "Relatório: %d novidades desde o último, %d imagens atrás no total.",
		"report_ok":  "Relatório: tudo em dia.",
		"keeps_data": "stateful",
		"pin":        "tag móvel, fixar %s",
		"unreach":    "Não consegui olhar: %s",
		"part":       "(%d/%d)",
		"more":       "… e mais %d. Lista completa: %s",
		"failed":     "⚠️ atualiza: a rodada de %s falhou: %s",
		"test_msg":   "🔔 atualiza: mensagem de teste do canal %q, pedida por %s. Nada a fazer.",
	},
}

func tr(lang string) map[string]string {
	if t, ok := texts[lang]; ok {
		return t
	}
	return texts["en"]
}

// line for one update: "• nextcloud 31.0.8 → 32.0.1 (major, stateful)\n  k8s:nextcloud"
// noMention: text from outside (image names, tags, hosts) never becomes a
// mention: a zero-width space after "@" keeps it plain text.
func noMention(s string) string { return strings.ReplaceAll(s, "@", "@\u200b") }

func updateLine(u Update, t map[string]string) string {
	var b strings.Builder
	mark := "•"
	if u.New {
		mark = "🆕"
	}
	name := groupName(u)
	fmt.Fprintf(&b, "%s %s %s → %s", mark, name, u.Tag, u.Latest)
	var tags []string
	if u.Level != "" && u.Level != "pin" {
		tags = append(tags, u.Level)
	}
	if u.Status == StFloating && u.Pin != "" {
		tags = append(tags, fmt.Sprintf(t["pin"], u.Pin))
	}
	if u.Data {
		tags = append(tags, t["keeps_data"])
	}
	if len(tags) > 0 {
		b.WriteString(" (" + strings.Join(tags, ", ") + ")")
	}
	b.WriteString("\n  " + strings.Join(u.Where, ", "))
	return noMention(b.String())
}

// messages: header + one block per update, split so each post fits in limit
// characters including the mentions and the "(1/3)" marker.
// groupName: "ghcr.io/jitsi/{jvb, web}" for a collapsed line, the image otherwise.
func groupName(u Update) string {
	name := shortImage(u.Image)
	if len(u.Group) > 1 {
		name = path.Dir(name) + "/{" + strings.Join(u.Group, ", ") + "}"
	}
	return name
}

// collapse: images of one project that run the same version in the same places
// and move the same way (jitsi web, jvb, prosody...) become one line.
func collapse(ups []Update) []Update {
	var out []Update
	idx := map[string]int{}
	for _, u := range ups {
		k := strings.Join([]string{path.Dir(u.Image), u.Tag, u.Latest, u.Status, u.Level, u.Pin,
			fmt.Sprint(u.Data, u.New), strings.Join(u.Where, ",")}, "|")
		base := path.Base(u.Image)
		if i, ok := idx[k]; ok && strings.Contains(u.Image, "/") {
			out[i].Group = append(out[i].Group, base)
			continue
		}
		u.Group = []string{base}
		idx[k] = len(out)
		out = append(out, u)
	}
	return out
}

// short: with a page to link to, a message that doesn't fit in one post becomes
// one post with the first lines and the link, instead of a thread.
func short(header string, ups []Update, mentions string, limit int, link string, t map[string]string) []string {
	ups = collapse(ups)
	body := header
	for i, u := range ups {
		line := updateLine(u, t)
		rest := len(ups) - i
		tail := fmt.Sprintf(t["more"], rest, link)
		if utf8.RuneCountInString(mentions+"\n\n"+body+"\n\n"+line+"\n\n"+tail) > limit {
			return []string{mentions + "\n\n" + body + "\n\n" + tail}
		}
		body += "\n\n" + line
	}
	return []string{mentions + "\n\n" + body}
}

func messages(header string, ups []Update, footer []string, mentions string, limit int, t map[string]string) []string {
	ups = collapse(ups)
	blocks := []string{header}
	for _, u := range ups {
		blocks = append(blocks, updateLine(u, t))
	}
	for _, f := range footer {
		blocks = append(blocks, noMention(f))
	}
	room := limit - utf8.RuneCountInString(mentions) - 12 // mentions + "\n\n" + " (10/10)"
	var parts []string
	cur := ""
	for _, b := range blocks {
		if utf8.RuneCountInString(b) > room { // one huge line: cut it
			b = string([]rune(b)[:room-1]) + "…"
		}
		if cur != "" && utf8.RuneCountInString(cur)+2+utf8.RuneCountInString(b) > room {
			parts = append(parts, cur)
			cur = ""
		}
		if cur != "" {
			cur += "\n\n"
		}
		cur += b
	}
	if cur != "" {
		parts = append(parts, cur)
	}
	for i := range parts {
		p := mentions + "\n\n" + parts[i]
		if len(parts) > 1 {
			p += " " + fmt.Sprintf(t["part"], i+1, len(parts))
		}
		parts[i] = p
	}
	return parts
}

// outgoing is what a round has to say: the news, or the report.
type outgoing struct {
	What   string // news | report
	Header string
	List   []Update
	Footer []string
	N      int // new versions in it
}

// compose: the posts for an account with these mentions and post length. Past one post,
// with a page to link to, the first lines and the link instead of a thread.
func compose(o outgoing, mentions string, limit int, reportURL string, t map[string]string) []string {
	parts := messages(o.Header, o.List, o.Footer, mentions, limit, t)
	if len(parts) > 1 && reportURL != "" {
		return short(o.Header, o.List, mentions, limit, reportURL, t)
	}
	return parts
}

// legacyLimit: the environment's account's post length (the instance's, at most
// ATUALIZA_MAX_CHARS).
func legacyLimit(ctx context.Context, c *config, m *Mastodon) int {
	limit := 500
	if c.mastoURL != "" {
		limit = m.Limit(ctx)
	}
	if c.maxChars > 0 {
		limit = min(limit, c.maxChars)
	}
	return limit
}

// sendLegacy posts through the environment's Mastodon account (no channel on the page).
func sendLegacy(ctx context.Context, c *config, hc *http.Client, ua string, out outgoing, t map[string]string) error {
	mentions := mentionsOf(c.notifyTo)
	if c.mastoURL == "" || c.mastoToken == "" || mentions == "" {
		return fmt.Errorf("something to say but ATUALIZA_MASTODON_URL/TOKEN/NOTIFY_TO not set")
	}
	m := &Mastodon{HTTP: hc, Base: c.mastoURL, Token: c.mastoToken, UA: ua}
	return m.Send(ctx, compose(out, mentions, legacyLimit(ctx, c, m), c.reportURL, t))
}

// Mastodon sends direct messages from the bot account.
type Mastodon struct {
	HTTP  *http.Client
	Base  string
	Token string
	UA    string
}

func (m *Mastodon) do(ctx context.Context, method, path string, body io.Reader, ctype string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(m.Base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.Token)
	req.Header.Set("User-Agent", m.UA)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("mastodon %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if v != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
	}
	return nil
}

// Limit: the instance's maximum post length (500 when it doesn't say).
func (m *Mastodon) Limit(ctx context.Context) int {
	var d struct {
		Configuration struct {
			Statuses struct {
				MaxCharacters int `json:"max_characters"`
			} `json:"statuses"`
		} `json:"configuration"`
	}
	if err := m.do(ctx, http.MethodGet, "/api/v2/instance", nil, "", &d); err != nil || d.Configuration.Statuses.MaxCharacters < 100 {
		return 500
	}
	return d.Configuration.Statuses.MaxCharacters
}

// Send the parts as a thread of direct messages.
func (m *Mastodon) Send(ctx context.Context, parts []string) error {
	reply := ""
	for _, p := range parts {
		f := url.Values{"status": {p}, "visibility": {"direct"}}
		if reply != "" {
			f.Set("in_reply_to_id", reply)
		}
		var st struct {
			ID string `json:"id"`
		}
		if err := m.do(ctx, http.MethodPost, "/api/v1/statuses", bytes.NewBufferString(f.Encode()),
			"application/x-www-form-urlencoded", &st); err != nil {
			return err
		}
		reply = st.ID
	}
	return nil
}

// mentionsOf: "gutocarvalho, ana@other.social" -> "@gutocarvalho @ana@other.social"
func mentionsOf(list string) string {
	var out []string
	for _, a := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		out = append(out, "@"+strings.TrimPrefix(a, "@"))
	}
	return strings.Join(out, " ")
}
