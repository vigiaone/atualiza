package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A repository index with a look-alike chart (falco-talon) before and after the one we want.
const helmIndex = `apiVersion: v1
entries:
  falco:
  - apiVersion: v2
    appVersion: 0.45.2
    name: falco
    version: 9.2.2
  - apiVersion: v2
    name: falco
    version: 9.3.0-rc.1
  - apiVersion: v2
    name: falco
    version: "9.1.0"
  falco-talon:
  - apiVersion: v2
    name: falco-talon
    version: 10.0.0
  zeta:
  - version: 1.0.0
    name: zeta
generated: "2026-12-10T00:00:00Z"
`

func TestHelmIndexVersions(t *testing.T) {
	got, err := helmIndexVersions(strings.NewReader(helmIndex), "falco")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "9.2.2 9.3.0-rc.1 9.1.0" {
		t.Fatalf("falco versions = %v", got)
	}
	got, _ = helmIndexVersions(strings.NewReader(helmIndex), "zeta")
	if strings.Join(got, " ") != "1.0.0" {
		t.Fatalf("zeta versions = %v", got)
	}
	if _, err := helmIndexVersions(strings.NewReader(helmIndex), "falcon"); err != errNotFound {
		t.Fatalf("missing chart: err = %v", err)
	}
	if v := classify("9.2.2", []string{"9.2.2", "9.3.0-rc.1", "9.1.0"}); v.Status != StOK {
		t.Fatalf("classify = %+v (a release candidate is not newer)", v)
	}
}

func TestHelmUpstream(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/charts/index.yaml" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(helmIndex))
	}))
	defer srv.Close()
	rules, err := parseRulesString("helm/falco helm " + srv.URL + "/charts|falco\nhelm/gone helm " + srv.URL + "/x|gone\n")
	if err != nil {
		t.Fatal(err)
	}
	u := &Upstream{HTTP: srv.Client(), UserAgent: "test"}
	if v := u.Check(context.Background(), rules, "helm/falco", "9.1.0"); v.Status != StBehind || v.Latest != "9.2.2" {
		t.Fatalf("falco 9.1.0: %+v", v)
	}
	// a chart whose source is gone must show up as unknown, never be hidden as LOCAL
	if v := u.Check(context.Background(), rules, "helm/gone", "1.0.0"); v.Status != StUnknown {
		t.Fatalf("gone: %+v", v)
	}
	if v := u.Check(context.Background(), nil, "helm/norule", "1.0.0"); v.Status == StLocal {
		t.Fatalf("chart without a rule hidden as LOCAL: %+v", v)
	}
	if _, err := parseRulesString("helm/x helm https://example.org/charts\n"); err == nil {
		t.Fatal("helm target without |chart accepted")
	}
}

func TestHelmChartItems(t *testing.T) {
	dep := "# comment\napiVersion: helm.cattle.io/v1\nkind: HelmChart\nmetadata:\n  name: envoy-gateway\n  namespace: kube-system\nspec:\n  chart: oci://docker.io/envoyproxy/gateway-helm\n  version: v1.9.5\n  targetNamespace: envoy-gateway-system\n  valuesContent: |-\n    image:\n      tag: x\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  namespace: other\n"
	items := k8sItems(map[string]string{"apps/envoy-gateway/deployment.yaml": dep})
	var got []string
	for _, it := range items {
		got = append(got, it.Namespace+" "+it.Image+" "+it.Tag)
	}
	if strings.Join(got, ";") != "envoy-gateway-system helm/gateway-helm v1.9.5" {
		t.Fatalf("items = %v", got)
	}
}
