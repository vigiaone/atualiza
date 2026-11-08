package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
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
