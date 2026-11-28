package render

import (
	"bytes"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"

	"github.com/bmscomp/kubectl-topo/internal/compare"
	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/testutil"
	"github.com/bmscomp/kubectl-topo/internal/topo"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const shopYAML = "../../testdata/shop.yaml"

// snapshot is the shop and unlabeled fixtures built into one Snapshot.
func snapshot(t *testing.T) model.Snapshot {
	r := testutil.LoadResources(t, shopYAML)
	r.Deployments = append(r.Deployments, testutil.LoadResources(t, "../../testdata/unlabeled.yaml").Deployments...)
	r.Context, r.Version = "kind-topo-a", "v1.31.0"
	return topo.Build(r, config.Default())
}

func shopApp(t *testing.T) model.App {
	for _, a := range snapshot(t).Apps {
		if a.Name == "shop" {
			return a
		}
	}
	t.Fatal("no shop app")
	return model.App{}
}

// shopReport compares shop with a copy whose api is 2.2, without redis, on a newer version.
func shopReport(t *testing.T) compare.Report {
	b := testutil.LoadResources(t, shopYAML)
	b.Deployments = slices.DeleteFunc(b.Deployments, func(d appsv1.Deployment) bool { return d.Name == "redis" })
	for i := range b.Deployments {
		if b.Deployments[i].Name == "api" {
			b.Deployments[i].Spec.Template.Spec.Containers[0].Image = "ghcr.io/acme/api:2.2"
		}
	}
	x, y := topo.Build(testutil.LoadResources(t, shopYAML), config.Default()), topo.Build(b, config.Default())
	x.Cluster.Version, y.Cluster.Version = "v1.31.0", "v1.32.0"
	return compare.Diff(x, y, config.CompareOptions{})
}

// golden renders v and compares it with testdata/<test name>.golden, rewriting it with -update.
func golden(t *testing.T, v any, format string) {
	t.Helper()
	var buf bytes.Buffer
	if err := Render(&buf, v, format); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", t.Name()+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != string(want) {
		t.Errorf("%s differs (go test -update rewrites it)\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

func TestRenderAppTable(t *testing.T)   { golden(t, shopApp(t), "table") }
func TestRenderAppMermaid(t *testing.T) { golden(t, shopApp(t), "mermaid") }
func TestRenderAppsTree(t *testing.T)   { golden(t, snapshot(t).Apps, "tree") }
func TestRenderAppsTable(t *testing.T)  { golden(t, snapshot(t).Apps, "table") }

// Mermaid puts a node in the first subgraph that mentions it, so an edge written
// inside checkout's subgraph would pull payments' Service into checkout's box.
func TestRenderAppsMermaid(t *testing.T) {
	checkout := model.Component{Kind: "Deployment", Name: "checkout", Namespace: "shop"}
	pay := model.Component{Kind: "Deployment", Name: "payments", Namespace: "shop"}
	paySvc := model.Component{Kind: "Service", Name: "payments", Namespace: "shop"}
	as := []model.App{
		{Name: "checkout", Namespace: "shop", Pattern: "monolith", Components: []model.Component{checkout},
			Edges: []model.Edge{{From: checkout.Key(), To: paySvc.Key(), Type: model.EdgeCalls, Inferred: true}}},
		{Name: "payments", Namespace: "shop", Pattern: "monolith", Components: []model.Component{pay, paySvc},
			Edges: []model.Edge{{From: paySvc.Key(), To: pay.Key(), Type: model.EdgeSelects}}},
	}
	golden(t, as, "mermaid")
	var buf bytes.Buffer
	if err := Render(&buf, as, "mermaid"); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Index(out, "-.->|calls|") < strings.LastIndex(out, "  end\n") {
		t.Errorf("edges must come after every subgraph:\n%s", out)
	}
}

func TestRenderClusterTable(t *testing.T) {
	s := snapshot(t)
	s.Cluster.Nodes = []model.Node{{Name: "topo-a-control-plane", Role: "control-plane", Arch: "arm64", OS: "linux", KubeletVersion: "v1.31.0", Ready: true}}
	s.Cluster.Namespaces = append(s.Cluster.Namespaces, "default") // misc is only known from its app
	golden(t, s, "table")
}

func TestRenderReportTable(t *testing.T)   { golden(t, shopReport(t), "table") }
func TestRenderReportMermaid(t *testing.T) { golden(t, shopReport(t), "mermaid") }

func TestRenderUnknownFormat(t *testing.T) {
	err := Render(io.Discard, shopApp(t), "xml")
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	for _, f := range []string{"table", "tree", "json", "yaml", "mermaid"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("error %q does not list %q", err, f)
		}
	}
}
