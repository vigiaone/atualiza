package main

import (
	"strings"
	"testing"
)

// saysWhereToReport: the link in the header and the block above the footer, once each, for this app.
func saysWhereToReport(t *testing.T, where, body string) {
	t.Helper()
	link := `href="https://relata.gutocarvalho.net/new/atualiza?lang=`
	if strings.Count(body, "report-top") != 1 || strings.Count(body, `<section class="report"`) != 1 || strings.Count(body, link) != 2 || strings.Count(body, `target="_blank" rel="noopener noreferrer"`) < 3 {
		t.Errorf("%s: link %d, block %d", where, strings.Count(body, "report-top"), strings.Count(body, `<section class="report"`))
	}
}

// Every page says where to report a problem: signed out, signed in, on goweb's own pages and where nothing was found.
func TestReportLinks(t *testing.T) {
	ts, _, _ := webServer(t, "Engenheiros")
	c := client(ts)
	_, body := get(t, c, ts.URL+"/release-notes")
	saysWhereToReport(t, "signed out", body)
	for _, p := range []string{"/login?next=/", "/", "/monitors", "/settings", "/api-docs", "/release-notes"} { // /login signs in at the instance
		_, body := get(t, c, ts.URL+p)
		saysWhereToReport(t, p, body)
	}
}
