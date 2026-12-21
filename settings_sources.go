package main

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
)

// Settings → Sources: where the rounds look. Git (Kubernetes manifests) can be set here;
// the SSH targets (and their skip lines) are listed with how the last round went; kubeconfig comes later.

type sshRow struct {
	Target
	Images int
	Note   string
}

type sourcesView struct {
	pageView
	Seen        sourcesSeen
	Files       filesSeen // the config file as the worker last read it (Files.Path empty: three text files)
	FilesLists  string
	FilesLoaded string
	Saved       GitSource
	HasSaved    bool
	Form        GitSource
	GitImages   int
	GitNote     string
	SSH         []sshRow
	CanEdit     bool
	Msg, Err    string
	ReportTime  time.Time
}

func (s *server) sourceRoutes(mux *http.ServeMux) {
	mux.Handle("GET /settings/sources", s.auth.Require(auth.Viewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderSources(w, r, http.StatusOK, r.URL.Query().Get("done"), "", nil)
	})))
	mux.Handle("POST /settings/sources", s.auth.Require(auth.Admin, s.auth.CSRF(http.HandlerFunc(s.handleSourcesSave))))
}

func (s *server) renderSources(w http.ResponseWriter, r *http.Request, status int, msg, errKey string, form *GitSource) {
	u, _ := s.auth.User(r)
	v := sourcesView{pageView: s.settingsView(w, r, "sources"), CanEdit: u.Level >= auth.Admin, Err: errKey}
	if _, err := s.st.getJSON("sources_seen", &v.Seen); err != nil {
		log.Printf("sources: %v", err)
	}
	if f, ok, err := s.st.FilesSeen(); err != nil {
		log.Printf("sources: %v", err)
	} else if ok {
		v.Files = f
		v.FilesLists = fmt.Sprintf(v.T["src_conf_counts"], len(f.Rules), len(f.Watch), f.Targets, f.Skips)
		if f.LoadedAt != nil {
			v.FilesLoaded = f.LoadedAt.In(s.cfg.loc).Format("2006-01-02 15:04")
		}
	}
	v.Saved, v.HasSaved, _ = s.st.GitSource()
	switch {
	case form != nil:
		v.Form = *form
	case v.HasSaved:
		v.Form = v.Saved
	default:
		v.Form = v.Seen.Git
		if v.Form.Ref == "" {
			v.Form.Ref, v.Form.Path = "main", "apps"
		}
	}
	if rep, ok, err := s.st.Report(); err == nil && ok {
		v.ReportTime = rep.At
		ssh := map[string]*sshRow{}
		for _, t := range v.Seen.SSH {
			v.SSH = append(v.SSH, sshRow{Target: t})
		}
		for i := range v.SSH {
			ssh[v.SSH[i].Name] = &v.SSH[i]
		}
		for _, it := range rep.Items {
			switch it.Source {
			case "k8s":
				v.GitImages++
			case "ssh":
				host, _, _ := strings.Cut(it.Where, "/")
				if row := ssh[host]; row != nil {
					row.Images++
				}
			}
		}
		for _, n := range rep.Notes {
			name, rest, ok := strings.Cut(n, ": ")
			if !ok {
				continue
			}
			if name == "k8s" {
				v.GitNote = rest
			} else if row := ssh[name]; row != nil {
				row.Note = rest
			}
		}
	} else {
		for _, t := range v.Seen.SSH {
			v.SSH = append(v.SSH, sshRow{Target: t})
		}
	}
	if _, ok := v.T["done_"+msg]; ok {
		v.Msg = "done_" + msg
	}
	s.renderPage(w, status, "sources.html", v)
}

func (s *server) handleSourcesSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "form")
		return
	}
	u, _ := s.auth.User(r)
	g := GitSource{Enabled: r.PostFormValue("enabled") == "1", GitLab: strings.TrimRight(strings.TrimSpace(r.PostFormValue("gitlab")), "/"),
		Project: strings.Trim(strings.TrimSpace(r.PostFormValue("project")), "/"), Ref: strings.TrimSpace(r.PostFormValue("ref")),
		Path: strings.Trim(strings.TrimSpace(r.PostFormValue("path")), "/"), By: u.Name, At: time.Now().UTC()}
	if err := g.Validate(); err != nil {
		s.renderSources(w, r, http.StatusUnprocessableEntity, "", "src_e_git", &g)
		return
	}
	if err := s.st.SaveGitSource(g); err != nil {
		log.Printf("sources save: %v", err)
		s.renderError(w, r, http.StatusInternalServerError, "internal")
		return
	}
	s.audit.write(u.ID, u.Level.String(), "source-git", g.GitLab+" "+g.Project+" "+g.Ref+" "+g.Path)
	http.Redirect(w, r, "/settings/sources?done=src_saved", http.StatusSeeOther)
}
