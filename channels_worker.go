package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/notify"
	"gitlab.gutocarvalho.net/open/base/goweb/seal"
)

// Notification channels, the worker's side. While no channel exists on the page, the
// Mastodon account in the environment is used as before; once one does, only the page's
// channels are (the ones on, set to receive that kind of message).

// receives: what a channel can get.
var receives = []string{"news", "report", "failures"}

func init() {
	notify.SetDefault("mattermost", "username", "atualiza")
	notify.SetDefault("email", "subject_prefix", "[atualiza]")
}

// channelOut is one channel ready to send.
type channelOut struct {
	notify.Channel
	values notify.Values
	tr     notify.Transport
}

// channels returns the page's channels that receive what. web=false: there is no channel
// at all (use the environment's account).
func (w *worker) channels(what string) (out []channelOut, web bool) {
	chans, err := w.st.Channels()
	if err != nil {
		log.Printf("channels: %v", err)
		return nil, false
	}
	if len(chans) == 0 {
		return nil, false
	}
	for _, c := range chans {
		if !c.Enabled || !c.Gets(what) {
			continue
		}
		co, err := w.openChannel(c)
		if err != nil {
			log.Printf("channel %q: %v", c.Name, err)
			w.record(c, what, err)
			continue
		}
		out = append(out, co)
	}
	return out, true
}

// openChannel opens a channel's secrets (bound to its kind, field and destination) and
// checks every value again: the page wrote them, the worker does not take them on trust.
func (w *worker) openChannel(c notify.Channel) (channelOut, error) {
	kind, ok := notify.KindByName(c.Kind)
	if !ok {
		return channelOut{}, fmt.Errorf("unknown kind %q", c.Kind)
	}
	values := notify.Values{}
	for k, v := range c.Settings {
		values[k] = v
	}
	for k, sealed := range c.Sealed {
		if w.key == nil {
			return channelOut{}, errors.New("the worker has no key (ATUALIZA_WORKER_KEY) to open its secrets")
		}
		v, err := w.key.OpenBound(sealed, kind.Binding(k, c.Settings))
		if err != nil {
			return channelOut{}, fmt.Errorf("%s: %v", k, err)
		}
		values[k] = v
	}
	clean, errs := kind.Check(values, nil)
	if len(errs) > 0 {
		return channelOut{}, fmt.Errorf("settings do not pass the checks (%s)", errs[0].Key)
	}
	return channelOut{Channel: c, values: clean, tr: kind.New(clean)}, nil
}

// deliver sends a round's message to every channel that receives it. It fails only when
// every channel failed (then nothing is marked as told, and the next round tries again).
func (w *worker) deliver(chans []channelOut) func(ctx context.Context, out outgoing) error {
	return func(ctx context.Context, out outgoing) error {
		if len(chans) == 0 {
			return nil
		}
		var errs []string
		for _, c := range chans {
			err := w.sendTo(ctx, c, out)
			w.record(c.Channel, label(out), err)
			if err != nil {
				errs = append(errs, c.Name+": "+err.Error())
			}
		}
		if len(errs) == len(chans) {
			return errors.New("no channel took the message: " + strings.Join(errs, "; "))
		}
		for _, e := range errs {
			log.Printf("channel %s", e)
		}
		return nil
	}
}

func label(out outgoing) string {
	if out.What == "news" {
		return fmt.Sprintf("news · %d", out.N)
	}
	return out.What
}

// sendTo writes the message the way the channel's kind reads best.
func (w *worker) sendTo(ctx context.Context, c channelOut, out outgoing) error {
	t := tr(w.cfg.lang)
	switch c.Kind {
	case "mastodon":
		parts := compose(out, mentionsOf(c.values.Str("mention", "")), c.values.Int("max_chars", 500), w.cfg.reportURL, t)
		var ms []notify.Message
		at := w.now().Unix()
		for i, p := range parts {
			// a retry after an error that did post must not post twice
			key := fmt.Sprintf("atualiza-%d-%s-%d-%d", c.ID, out.What, at, i)
			ms = append(ms, notify.Message{Subject: out.What, Text: strings.TrimLeft(p, "\n"), Key: key})
		}
		if th, ok := c.tr.(notify.Threader); ok {
			return th.Thread(ctx, ms)
		}
		for _, m := range ms {
			if err := c.tr.Send(ctx, m); err != nil {
				return err
			}
		}
		return nil
	case "mattermost":
		text := strings.Join(compose(out, "", 1<<20, "", t), "\n\n")
		return c.tr.Send(ctx, notify.Message{Subject: out.What, Text: mmEscape(strings.TrimLeft(text, "\n"))})
	case "email":
		text := strings.Join(compose(out, "", 1<<20, "", t), "\n\n")
		return c.tr.Send(ctx, notify.Message{Subject: out.Header, Text: strings.TrimLeft(text, "\n") + "\n"})
	case "slack":
		text := strings.Join(compose(out, "", 1<<20, "", t), "\n\n")
		return c.tr.Send(ctx, notify.Message{Subject: out.What, Text: slackEscape(strings.TrimLeft(text, "\n"))})
	case "ntfy":
		// a push notification: the header as title, the list as body (the transport cuts it at
		// ntfy's 4 KB), with the page as the way to the rest
		text := strings.Join(compose(out, "", 1<<20, "", t), "\n\n")
		m := notify.Message{Subject: out.Header, Text: strings.TrimLeft(text, "\n")}
		if out.What == "news" {
			m.Tags = []string{"arrow_up"}
		}
		return c.tr.Send(ctx, m)
	}
	return fmt.Errorf("%s: no format for this kind yet", c.Kind)
}

// sendText sends a plain notice (failure, test).
func (w *worker) sendText(ctx context.Context, c channelOut, subject, text string) error {
	if c.Kind == "mastodon" {
		if m := mentionsOf(c.values.Str("mention", "")); m != "" {
			text = m + " " + text
		}
	}
	if c.Kind == "mattermost" {
		text = mmEscape(text)
	}
	if c.Kind == "slack" {
		text = slackEscape(text)
	}
	return c.tr.Send(ctx, notify.Message{Subject: subject, Text: noMention(text)})
}

func (w *worker) record(c notify.Channel, what string, err error) {
	d := notify.Delivery{At: w.now().UTC(), ChannelID: c.ID, Channel: c.Name, What: what, OK: err == nil}
	if err != nil {
		d.Error = err.Error() // transports only report scheme://host
	}
	if e := w.st.RecordDelivery(d); e != nil {
		log.Printf("delivery: %v", e)
	}
}

// failureNotice tells the channels that asked for it that a round failed. It has its own
// time: the round's may be what ran out.
func (w *worker) failureNotice(_ context.Context, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	chans, web := w.channels("failures")
	if !web {
		return
	}
	text := fmt.Sprintf(tr(w.cfg.lang)["failed"], w.now().In(w.cfg.loc).Format("2006-01-02 15:04"), err.Error())
	for _, c := range chans {
		e := w.sendText(ctx, c, "round failed", text)
		w.record(c.Channel, "failure", e)
	}
}

// testChannel sends a test message through one channel.
func (w *worker) testChannel(ctx context.Context, payload, by string) (string, bool) {
	id, err := strconv.ParseInt(payload, 10, 64)
	if err != nil {
		return "bad channel id", false
	}
	c, err := w.st.Channel(id)
	if err != nil {
		return fmt.Sprintf("channel %d: %v", id, err), false
	}
	co, err := w.openChannel(c)
	if err != nil {
		w.record(c, "test", err)
		return c.Name + ": " + err.Error(), false
	}
	err = w.sendText(ctx, co, "test", fmt.Sprintf(tr(w.cfg.lang)["test_msg"], c.Name, by))
	w.record(c, "test", err)
	if err != nil {
		return c.Name + ": " + err.Error(), false
	}
	return c.Name + ": test sent", true
}

// importChannels turns the environment's Mastodon account into a channel on the page,
// sealing its token with the worker's own key. Only when no channel exists yet.
func (w *worker) importChannels(ctx context.Context, by string) (string, bool) {
	if w.key == nil {
		return "the worker has no key (ATUALIZA_WORKER_KEY): secrets cannot be sealed", false
	}
	if chans, err := w.st.Channels(); err != nil || len(chans) > 0 {
		return "channels exist already: nothing imported", false
	}
	c := w.cfg
	if c.mastoURL == "" || c.mastoToken == "" {
		return "no Mastodon account in the environment to import", false
	}
	kind, _ := notify.KindByName("mastodon")
	m := &Mastodon{HTTP: &http.Client{Timeout: 30 * time.Second}, Base: c.mastoURL, Token: c.mastoToken, UA: "atualiza/" + version}
	settings := notify.Values{"instance": strings.TrimRight(c.mastoURL, "/"), "mention": c.notifyTo, "visibility": "direct",
		"max_chars": strconv.Itoa(legacyLimit(ctx, c, m))}
	if _, errs := kind.Check(settings, map[string]bool{"token": true}); len(errs) > 0 {
		return fmt.Sprintf("the environment's account does not pass the checks (%s)", errs[0].Key), false
	}
	sealed, err := seal.SealBound(w.key.PublicHex(), c.mastoToken, kind.Binding("token", settings))
	if err != nil {
		return err.Error(), false
	}
	host := strings.TrimPrefix(strings.TrimPrefix(settings["instance"], "https://"), "http://")
	ch := notify.Channel{Kind: "mastodon", Name: "Mastodon " + mentionsOf(c.notifyTo) + " (" + host + ")", Enabled: true,
		Settings: settings, Sealed: map[string]string{"token": sealed}, Receives: []string{"news", "report"}}
	if _, err := w.st.CreateChannel(ch, by, w.now().UTC()); err != nil {
		return err.Error(), false
	}
	return "imported " + ch.Name, true
}

// slackEscape keeps outside text (tags, image names) from becoming Slack markup: &, < and >
// are the only characters Slack reads as control (links, mentions such as <!channel>).
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// mmEscape escapes Markdown word by word, so text from outside (tags, image names) can't
// make links or formatting in Mattermost; plain https links stay clickable.
func mmEscape(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		words := strings.Split(l, " ")
		for j, wd := range words {
			if !bareURL.MatchString(wd) {
				words[j] = mmSpecial.ReplaceAllString(wd, `\$1`)
			}
		}
		lines[i] = strings.Join(words, " ")
	}
	return strings.Join(lines, "\n")
}

var (
	mmSpecial = regexp.MustCompile("([\\\\`*_{}\\[\\]()#+!|>~<-])")
	bareURL   = regexp.MustCompile("^https://[^\\s\\[\\]()<>!*`\\\\]+$")
)
