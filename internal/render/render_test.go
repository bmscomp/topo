package render

import (
	"bytes"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"

	"github.com/bmscomp/topo/internal/compare"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
	"github.com/bmscomp/topo/internal/topo"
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

func TestMermaidIDsUnique(t *testing.T) {
	for _, p := range [][2]string{{"Deployment/shop/my-api", "Deployment/shop/my.api"}, {"a_b", "a-b"}} {
		if id(p[0]) == id(p[1]) {
			t.Errorf("id(%q) = id(%q) = %q", p[0], p[1], id(p[0]))
		}
	}
	// a pinned value: ids must not change between calls or runs
	if got, want := id("Deployment/shop/my-api"), "Deployment_2fshop_2fmy_2dapi"; got != want {
		t.Errorf("id = %q, want %q", got, want)
	}
}

// Every label form (one bracket shape per role) must carry the escaped name.
func TestMermaidEscapesQuotes(t *testing.T) {
	forms := map[model.Role]string{"": `["`, model.RoleBackend: `("`, model.RoleJob: `[["`, model.RoleDatabase: `[("`,
		model.RoleQueue: `>"`, model.RoleConfig: `[/"`, model.RoleExternal: `(["`}
	var cs []model.Component
	for r := range forms {
		cs = append(cs, model.Component{Kind: "Deployment", Name: `we"ird-` + string(r), Namespace: "shop", Role: r, Images: []string{`img"`}})
	}
	as := []model.App{{Name: `we"ird`, Namespace: "shop", Pattern: "monolith", Components: cs}}
	r := compare.Report{Gaps: []compare.Gap{{Scope: "image", Path: `shop/we"ird`, Kind: compare.Changed, A: `a"`, B: `b"`},
		{Scope: "component", Path: `shop/o"nly`, Kind: compare.MissingInB}}}
	for _, v := range []any{as, r} {
		var buf bytes.Buffer
		if err := Render(&buf, v, "mermaid"); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, "#quot;") {
			t.Errorf("no #quot; in:\n%s", out)
		}
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "%%") {
				continue // the init line is JSON
			}
			if i, j := strings.Index(l, `"`), strings.LastIndex(l, `"`); i < j && strings.Contains(l[i+1:j], `"`) {
				t.Errorf("unescaped quote in label: %s", l)
			}
		}
	}
	var buf bytes.Buffer
	if err := Render(&buf, as, "mermaid"); err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if want := id(c.Key()) + forms[c.Role] + "<b>we#quot;ird"; !strings.Contains(buf.String(), want) {
			t.Errorf("no %s in:\n%s", want, buf.String())
		}
	}
	if !strings.Contains(buf.String(), `subgraph shop_2fwe_22ird ["shop/we#quot;ird (monolith)"]`) {
		t.Errorf("subgraph title not escaped:\n%s", buf.String())
	}
}

func TestRenderClusterTable(t *testing.T) {
	s := snapshot(t)
	s.Cluster.Nodes = []model.Node{{Name: "topo-a-control-plane", Role: "control-plane", Arch: "arm64", OS: "linux", KubeletVersion: "v1.31.0", Ready: true}}
	s.Cluster.Namespaces = append(s.Cluster.Namespaces, "default") // misc is only known from its app
	golden(t, s, "table")
}

func TestRenderReportTable(t *testing.T)    { golden(t, shopReport(t), "table") }
func TestRenderReportTableIso(t *testing.T) { golden(t, compare.Report{Iso: true}, "table") }
func TestRenderReportMermaid(t *testing.T)  { golden(t, shopReport(t), "mermaid") }

func TestRenderUnknownFormat(t *testing.T) {
	err := Render(io.Discard, shopApp(t), "xml")
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	for _, f := range []string{"table", "tree", "json", "yaml", "mermaid", "dot"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("error %q does not list %q", err, f)
		}
	}
}

func TestRenderAppTableNoEdgesHasNoInteractions(t *testing.T) {
	a := model.App{Name: "solo", Namespace: "x", Pattern: "monolith",
		Components: []model.Component{{Kind: "Deployment", Name: "solo", Namespace: "x"}}}
	var buf bytes.Buffer
	if err := Render(&buf, a, "table"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "INTERACTIONS") {
		t.Errorf("empty INTERACTIONS section printed:\n%s", buf.String())
	}
}

func TestRenderAppTableOperatorReplicas(t *testing.T) {
	a := model.App{Name: "kafka", Namespace: "x", Pattern: "monolith",
		Components: []model.Component{{Kind: "StrimziPodSet", Name: "brokers", Namespace: "x", Replicas: 3}}}
	var buf bytes.Buffer
	if err := Render(&buf, a, "table"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "\nStrimziPodSet   brokers   -      -        3 ") {
		t.Errorf("want StrimziPodSet replicas 3:\n%s", buf.String())
	}
}

func TestRenderAppDot(t *testing.T)    { golden(t, shopApp(t), "dot") }
func TestRenderReportDot(t *testing.T) { golden(t, shopReport(t), "dot") }

// Like mermaid, Graphviz puts a node in the first subgraph that mentions it.
func TestRenderAppsDot(t *testing.T) {
	checkout := model.Component{Kind: "Deployment", Name: "checkout", Namespace: "shop"}
	pay := model.Component{Kind: "Deployment", Name: "payments", Namespace: "shop"}
	paySvc := model.Component{Kind: "Service", Name: "payments", Namespace: "shop"}
	as := []model.App{
		{Name: "checkout", Namespace: "shop", Pattern: "monolith", Components: []model.Component{checkout},
			Edges: []model.Edge{{From: checkout.Key(), To: paySvc.Key(), Type: model.EdgeCalls, Inferred: true}}},
		{Name: "payments", Namespace: "shop", Pattern: "monolith", Components: []model.Component{pay, paySvc},
			Edges: []model.Edge{{From: paySvc.Key(), To: pay.Key(), Type: model.EdgeSelects}}},
	}
	golden(t, as, "dot")
}

// A ConfigMap both apps mount is a component of each; Graphviz allows a node in one cluster only.
func TestRenderAppsDotSharedComponentOnce(t *testing.T) {
	cm := model.Component{Kind: "ConfigMap", Name: "common", Namespace: "shop"}
	var as []model.App
	for _, n := range []string{"a", "b"} {
		d := model.Component{Kind: "Deployment", Name: n, Namespace: "shop"}
		as = append(as, model.App{Name: n, Namespace: "shop", Pattern: "monolith", Components: []model.Component{cm, d},
			Edges: []model.Edge{{From: d.Key(), To: cm.Key(), Type: model.EdgeMounts}}})
	}
	var buf bytes.Buffer
	if err := Render(&buf, as, "dot"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), `"ConfigMap/shop/common" [label="ConfigMap/common"`); n != 1 {
		t.Errorf("shared ConfigMap declared %d times, want 1:\n%s", n, buf.String())
	}
}

func TestRenderReportDotIso(t *testing.T) { golden(t, compare.Report{Iso: true}, "dot") }

func TestDotEscapes(t *testing.T) {
	if got, want := dotQuote("a\\b\"c\nd"), `"a\\b\"c\nd"`; got != want {
		t.Errorf("dotQuote = %s, want %s", got, want)
	}
}

// TestDotParses runs Graphviz on every dot output when it is installed.
func TestDotParses(t *testing.T) {
	bin, err := exec.LookPath("dot")
	if err != nil {
		t.Skip("graphviz not installed")
	}
	c := model.Component{Kind: "Deployment", Name: `we"ird\\`, Namespace: "shop"}
	odd := []model.App{{Name: `we"ird`, Namespace: "shop", Pattern: "monolith", Components: []model.Component{c}}}
	for _, v := range []any{snapshot(t), snapshot(t).Apps, shopApp(t), shopReport(t), compare.Report{Iso: true}, odd} {
		var buf bytes.Buffer
		if err := Render(&buf, v, "dot"); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "-Tsvg", "-o", os.DevNull)
		cmd.Stdin = &buf
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("dot rejects %T: %v %s", v, err, out)
		}
	}
}

func TestRenderReportAcceptedCount(t *testing.T) {
	for n, want := range map[int]string{1: "ISO: yes (1 gap accepted)\n", 2: "ISO: yes (2 gaps accepted)\n"} {
		var buf bytes.Buffer
		if err := Render(&buf, compare.Report{Iso: true, Accepted: make([]compare.Gap, n)}, "table"); err != nil {
			t.Fatal(err)
		}
		if buf.String() != want {
			t.Errorf("%d accepted: got %q, want %q", n, buf.String(), want)
		}
	}
}
