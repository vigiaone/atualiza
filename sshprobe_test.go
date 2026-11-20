package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// sshServer: a tiny SSH server that accepts one client key and answers any
// exec with the given output, like a host whose key has a forced command.
func sshServer(t *testing.T, client ssh.PublicKey, output string) (addr string, hostKey ssh.PublicKey) {
	_, hpriv, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hpriv)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(client.Marshal()) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	// an ECDSA key first: the client must still pick the recorded ed25519 one
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	es, _ := ssh.NewSignerFromKey(ek)
	cfg.AddHostKey(es)
	cfg.AddHostKey(hs)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, creqs, _ := nch.Accept()
					go func() {
						for r := range creqs {
							r.Reply(r.Type == "exec", nil)
							if r.Type == "exec" {
								ch.Write([]byte(output))
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String(), hs.PublicKey()
}

func TestSSHProbe(t *testing.T) {
	dir := t.TempDir()
	cpub, cpriv, _ := ed25519.GenerateKey(rand.Reader)
	blk, _ := ssh.MarshalPrivateKey(cpriv, "")
	keyFile := filepath.Join(dir, "id_ed25519")
	os.WriteFile(keyFile, pem.EncodeToMemory(blk), 0o600)
	sshPub, _ := ssh.NewPublicKey(cpub)

	addr, hostKey := sshServer(t, sshPub, "-|kuma|louislam/uptime-kuma:2.5.7|kuma|/opt/kuma|kuma|Up\n")
	other, _ := sshServer(t, sshPub, "-|x|y:1|||| Up\n") // a host we never saw

	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, []byte(knownhosts.Line([]string{addr}, hostKey)+"\n"), 0o600)
	cfg, err := newSSHConfig(keyFile, kh)
	if err != nil {
		t.Fatal(err)
	}
	p := &SSHProbe{Targets: []Target{{"kuma", addr, "root"}, {"stranger", other, "root"}}, Config: cfg, Timeout: 10 * time.Second, Parallel: 2}
	items, notes := p.Items(context.Background())
	if len(items) != 1 || items[0].Where != "kuma" || items[0].Image != "louislam/uptime-kuma" {
		t.Errorf("items: %+v", items)
	}
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "stranger: no access") || !strings.Contains(notes[0], "key") {
		t.Errorf("an unknown host key must be refused: %q", notes)
	}
}

func TestParseTargetsSkips(t *testing.T) {
	file := strings.Join([]string{
		"# a skip may come before the target it names",
		"skip pve1/ci-runner",
		"skip pve2/gitlab-runner runner-*-project-*-concurrent-* # job containers",
		"pve1   pve1.example.org:44400   atualiza",
		"pve2   pve2.example.org",
		"skip pve2/- FORGEJO-ACTIONS-TASK-* GITEA-ACTIONS-TASK-*",
	}, "\n")
	ts, skips, err := parseTargetsFile(strings.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].Name != "pve1" || ts[1].Addr != "pve2.example.org:22" {
		t.Errorf("targets: %+v", ts)
	}
	want := []Skip{
		{Target: "pve1", Guest: "ci-runner"},
		{Target: "pve2", Guest: "gitlab-runner", Globs: []string{"runner-*-project-*-concurrent-*"}},
		{Target: "pve2", Guest: "-", Globs: []string{"FORGEJO-ACTIONS-TASK-*", "GITEA-ACTIONS-TASK-*"}},
	}
	if fmt.Sprint(skips) != fmt.Sprint(want) {
		t.Errorf("skips: %+v", skips)
	}
	// parseTargets (the old entry point) still returns only the targets
	if only, err := parseTargets(strings.NewReader(file)); err != nil || len(only) != 2 {
		t.Errorf("parseTargets: %+v %v", only, err)
	}

	for _, c := range []struct{ file, want string }{
		{"pve1 a:22\nskip\n", "line 2"},
		{"pve1 a:22\nskip pve1\n", "line 2"},
		{"pve1 a:22\nskip /ci\n", "line 2"},
		{"pve1 a:22\nskip pve1/\n", "line 2"},
		{"pve1 a:22\nskip pve1/a/b\n", "line 2"},
		{"pve1 a:22\n\nskip pve1/ci [abc\n", "line 3"},
		{"pve1 a:22\nskip nowhere/ci\n", `line 2: skip names "nowhere"`},
		{"skip later/ci\npve1 a:22\n", `line 1: skip names "later"`},
		{"pve1 a:22\nskip pve1/ci x-*\nskip pve1/ci y-*\n", "line 3"},
	} {
		_, _, err := parseTargetsFile(strings.NewReader(c.file))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: want an error with %q, got %v", c.file, c.want, err)
		}
	}
}

func TestApplySkips(t *testing.T) {
	out := strings.Join([]string{
		"-|gitlab-runner|gitlab/gitlab-runner:v19.6.0|||| Up",
		"-|FORGEJO-ACTIONS-TASK-812_WORKFLOW-3f2a_JOB-build|devkitpro/devkitppc:20260503|||| Up",
		"-|kuma|louislam/uptime-kuma:2.5.7|kuma|/opt/kuma|kuma|Up",
		"forgejo-runner|FORGEJO-ACTIONS-TASK-813_WORKFLOW-9c1d_JOB-test|devkitpro/devkitppc:20260503|||| Up",
		"forgejo-runner|GITEA-ACTIONS-TASK-7_WORKFLOW-aa_JOB-x|node:20|||| Up",
		"gitlab-runner-public|gitlab-runner|gitlab/gitlab-runner:v19.6.0|||| Up",
		"gitlab-runner-public|runner-t3abcdef-project-42-concurrent-0-0a1b2c3d-build-2|golang:1.26|||| Up",
		"gitlab-runner-public|runner-t3abcdef-project-42-concurrent-1-9f8e7d6c-postgres-0|postgres:17|||| Up",
		"ns1|dns-server|technitium/dns-server:15.6.2|dns|/opt/technitium|dns|Up",
	}, "\n")
	items, _ := probeItems("pve1", out)
	k8s := Item{Source: "k8s", Where: "pve1", Container: "anything", Image: "x", Tag: "1"}
	items = append(items, k8s)
	skips := []Skip{
		// the whole guest
		{Target: "pve1", Guest: "forgejo-runner"},
		// only the job containers
		{Target: "pve1", Guest: "gitlab-runner-public", Globs: []string{"runner-*-project-*-concurrent-*"}},
		// the host itself
		{Target: "pve1", Guest: "-", Globs: []string{"FORGEJO-ACTIONS-TASK-*"}},
		// a guest of the same name on another target
		{Target: "pve2", Guest: "ns1"},
	}
	kept, skipped := applySkips(items, skips)
	var got []string
	for _, it := range kept {
		got = append(got, it.Where+" "+it.Container)
	}
	want := []string{"pve1 gitlab-runner", "pve1 kuma", "pve1/gitlab-runner-public gitlab-runner", "pve1/ns1 dns-server", "pve1 anything"}
	if strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("kept:\n got %q\nwant %q", got, want)
	}
	if skipped["pve1"] != 1 || skipped["pve1/forgejo-runner"] != 2 || skipped["pve1/gitlab-runner-public"] != 2 || len(skipped) != 3 {
		t.Errorf("skipped: %v", skipped)
	}
	if s := skipSummary(skipped); s != "5 containers skipped (pve1 1, pve1/forgejo-runner 2, pve1/gitlab-runner-public 2)" {
		t.Errorf("summary: %q", s)
	}
	if s := skipSummary(map[string]int{}); s != "0 containers skipped" {
		t.Errorf("empty summary: %q", s)
	}
	// untouched without skips
	if kept, _ := applySkips(items, nil); len(kept) != len(items) {
		t.Errorf("no skips dropped %d items", len(items)-len(kept))
	}
}
