package compare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
	"github.com/bmscomp/topo/internal/topo"
)

const shopYAML = "../../testdata/shop.yaml"

func shop(t *testing.T) collect.Resources { return testutil.LoadResources(t, shopYAML) }

func build(r collect.Resources) model.Snapshot { return topo.Build(r, config.Default()) }

func hasGap(r Report, g Gap) bool { return slices.Contains(r.Gaps, g) }

func TestDiffIdentical(t *testing.T) {
	r := Diff(build(shop(t)), build(shop(t)), config.CompareOptions{})
	if !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("iso = %v, gaps = %+v; want iso, no gaps", r.Iso, r.Gaps)
	}
	// jq '.gaps[]' fails on null
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"gaps":[]`, `"summary":{}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("json lacks %s: %s", want, b)
		}
	}
}

func TestDiffImageTag(t *testing.T) {
	b := shop(t)
	for i := range b.Deployments {
		if b.Deployments[i].Name == "api" {
			b.Deployments[i].Spec.Template.Spec.Containers[0].Image = "ghcr.io/acme/api:2.2"
		}
	}
	r := Diff(build(shop(t)), build(b), config.CompareOptions{})
	want := Gap{Scope: "image", Path: "shop/shop/Deployment/api", Kind: Changed, A: "ghcr.io/acme/api:2.1", B: "ghcr.io/acme/api:2.2"}
	if r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("iso = %v, gaps = %+v; want not iso, [%+v]", r.Iso, r.Gaps, want)
	}
	if r.Summary["image"] != 1 {
		t.Errorf("summary = %v, want image: 1", r.Summary)
	}
	if r := Diff(build(shop(t)), build(b), config.CompareOptions{IgnoreTags: true}); !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("IgnoreTags: iso = %v, gaps = %+v; want iso", r.Iso, r.Gaps)
	}
}

func TestDiffMissingComponent(t *testing.T) {
	b := shop(t)
	b.Deployments = slices.DeleteFunc(b.Deployments, func(d appsv1.Deployment) bool { return d.Name == "redis" })
	r := Diff(build(shop(t)), build(b), config.CompareOptions{})
	for _, g := range []Gap{
		{Scope: "component", Path: "shop/shop/Deployment/redis", Kind: MissingInB},
		{Scope: "edge", Path: "shop/shop/Service/redis→Deployment/redis selects", Kind: MissingInB},
	} {
		if !hasGap(r, g) {
			t.Errorf("missing gap %+v in %+v", g, r.Gaps)
		}
	}
	if r.Iso {
		t.Error("iso = true, want false")
	}
}

func TestDiffPatternChange(t *testing.T) {
	b := shop(t)
	b.Deployments = slices.DeleteFunc(b.Deployments, func(d appsv1.Deployment) bool { return d.Name == "worker" })
	b.StatefulSets = slices.DeleteFunc(b.StatefulSets, func(s appsv1.StatefulSet) bool { return s.Name == "rabbitmq" })
	b.Services = slices.DeleteFunc(b.Services, func(s corev1.Service) bool { return s.Name == "rabbitmq" })
	r := Diff(build(shop(t)), build(b), config.CompareOptions{})
	if g := (Gap{Scope: "pattern", Path: "shop/shop", Kind: Changed, A: "event-driven", B: "n-tier"}); !hasGap(r, g) {
		t.Errorf("missing gap %+v in %+v", g, r.Gaps)
	}
}

// loadIn loads a fixture with every object of namespace from moved to namespace ns.
func loadIn(t *testing.T, fixture, from, ns string) collect.Resources {
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), filepath.Base(fixture))
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "namespace: "+from+"\n", "namespace: "+ns+"\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return testutil.LoadResources(t, path)
}

func TestDiffMatchByName(t *testing.T) {
	a, b := build(loadIn(t, shopYAML, "shop", "shop-prod")), build(loadIn(t, shopYAML, "shop", "shop-staging"))
	r := Diff(a, b, config.CompareOptions{})
	if r.Iso || !hasGap(r, Gap{Scope: "app", Path: "shop-prod/shop", Kind: MissingInB}) || !hasGap(r, Gap{Scope: "app", Path: "shop-staging/shop", Kind: MissingInA}) {
		t.Errorf("without MatchByName: iso = %v, gaps = %+v; want both apps missing", r.Iso, r.Gaps)
	}
	if r := Diff(a, b, config.CompareOptions{MatchByName: true}); !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("MatchByName: iso = %v, gaps = %+v; want iso", r.Iso, r.Gaps)
	}
	// Unlabeled workloads form app "ns:<namespace>", which must match across namespaces too.
	const unlabeled = "../../testdata/unlabeled.yaml"
	a, b = build(loadIn(t, unlabeled, "misc", "shop-prod")), build(loadIn(t, unlabeled, "misc", "shop-staging"))
	o := config.CompareOptions{MatchByName: true}
	if r := Diff(a, b, o); !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("MatchByName unlabeled: iso = %v, gaps = %+v; want iso", r.Iso, r.Gaps)
	}
	// Another unlabeled namespace on both sides (local-path-storage on kind) must not stop the pairing.
	lpp := model.App{Namespace: "local-path-storage", Name: "ns:local-path-storage", Components: []model.Component{
		{Kind: "Deployment", Name: "local-path-provisioner", Namespace: "local-path-storage", Images: []string{"lpp:1"}},
	}}
	a.Apps, b.Apps = append(a.Apps, lpp), append(b.Apps, lpp)
	if r := Diff(a, b, o); !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("MatchByName unlabeled + local-path-storage: iso = %v, gaps = %+v; want iso", r.Iso, r.Gaps)
	}
	a.Apps = []model.App{lpp}
	want := []Gap{{Scope: "app", Path: "ns:shop-staging", Kind: MissingInA}}
	if r := Diff(a, b, o); r.Iso || !slices.Equal(r.Gaps, want) {
		t.Errorf("MatchByName only local-path-storage in A: iso = %v, gaps = %+v; want not iso, %+v", r.Iso, r.Gaps, want)
	}
}

func TestDiffMatchByNameRepeatedName(t *testing.T) {
	redis := func(ns, image string) model.App {
		return model.App{Namespace: ns, Name: "redis", Components: []model.Component{{Kind: "Deployment", Name: "redis", Namespace: ns, Images: []string{image}}}}
	}
	o := config.CompareOptions{MatchByName: true}
	a := model.Snapshot{Apps: []model.App{redis("team-a", "redis:6"), redis("team-b", "redis:7")}}
	b := model.Snapshot{Apps: []model.App{redis("team-a", "redis:5"), redis("team-b", "redis:7")}}
	want := Gap{Scope: "image", Path: "team-a/redis/Deployment/redis", Kind: Changed, A: "redis:6", B: "redis:5"}
	if r := Diff(a, b, o); r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("iso = %v, gaps = %+v; want not iso, [%+v]", r.Iso, r.Gaps, want)
	}
	b.Apps = b.Apps[:1]
	if r := Diff(a, b, o); r.Iso || !hasGap(r, Gap{Scope: "app", Path: "team-b/redis", Kind: MissingInB}) {
		t.Errorf("iso = %v, gaps = %+v; want team-b/redis missing_in_b", r.Iso, r.Gaps)
	}
	// Once in A, twice in B: both sides keep namespaces, so team-a/redis is still compared.
	a.Apps = []model.App{redis("team-a", "redis:6")}
	b.Apps = []model.App{redis("team-a", "redis:5"), redis("team-b", "redis:7")}
	gaps := []Gap{want, {Scope: "app", Path: "team-b/redis", Kind: MissingInA}}
	if r := Diff(a, b, o); r.Iso || !slices.Equal(r.Gaps, gaps) {
		t.Errorf("asymmetric: iso = %v, gaps = %+v; want not iso, %+v", r.Iso, r.Gaps, gaps)
	}
}

func TestDiffClusterVersionNotBreakingIso(t *testing.T) {
	a, b := build(shop(t)), build(shop(t))
	a.Cluster.Version, b.Cluster.Version = "v1.31.0", "v1.32.0"
	r := Diff(a, b, config.CompareOptions{})
	want := Gap{Scope: "cluster", Path: "version", Kind: Changed, A: "v1.31.0", B: "v1.32.0"}
	if !r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("iso = %v, gaps = %+v; want iso, [%+v]", r.Iso, r.Gaps, want)
	}
}

func TestDiffIgnoreKinds(t *testing.T) {
	b := shop(t)
	b.HPAs = nil
	if r := Diff(build(shop(t)), build(b), config.CompareOptions{}); r.Iso {
		t.Error("without IgnoreKinds: iso = true, want false")
	}
	if r := Diff(build(shop(t)), build(b), config.CompareOptions{IgnoreKinds: []string{"HorizontalPodAutoscaler"}}); !r.Iso || len(r.Gaps) != 0 {
		t.Errorf("IgnoreKinds: iso = %v, gaps = %+v; want iso", r.Iso, r.Gaps)
	}
}

func TestDiffReplicas(t *testing.T) {
	b := build(shop(t))
	for i, c := range b.Apps[0].Components {
		switch c.Key() {
		case "Deployment/shop/worker":
			b.Apps[0].Components[i].Replicas = 5
		case "Deployment/shop/api": // scaled by an HPA, so its replicas are not a gap
			b.Apps[0].Components[i].Replicas = 4
		}
	}
	r := Diff(build(shop(t)), b, config.CompareOptions{})
	if want := (Gap{Scope: "replicas", Path: "shop/shop/Deployment/worker", Kind: Changed, A: "3", B: "5"}); r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("gaps = %+v, want [%+v]", r.Gaps, want)
	}
	if r := Diff(build(shop(t)), b, config.CompareOptions{IgnoreReplicas: true}); !r.Iso {
		t.Errorf("IgnoreReplicas: gaps = %+v, want iso", r.Gaps)
	}
}

// setComponent applies f to the component of s with key k.
func setComponent(t *testing.T, s model.Snapshot, k string, f func(*model.Component)) {
	for i, c := range s.Apps[0].Components {
		if c.Key() == k {
			f(&s.Apps[0].Components[i])
			return
		}
	}
	t.Fatalf("no component %s", k)
}

func TestDiffRoleChange(t *testing.T) {
	a, b := build(shop(t)), build(shop(t))
	setComponent(t, b, "StatefulSet/shop/postgres", func(c *model.Component) { c.Role = model.RoleBackend })
	r := Diff(a, b, config.CompareOptions{})
	if want := (Gap{Scope: "role", Path: "shop/shop/StatefulSet/postgres", Kind: Changed, A: "database", B: "backend"}); r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("iso = %v, gaps = %+v; want not iso, [%+v]", r.Iso, r.Gaps, want)
	}
}

func TestDiffExposureChange(t *testing.T) {
	a, b := build(shop(t)), build(shop(t))
	setComponent(t, b, "Deployment/shop/worker", func(c *model.Component) { c.Exposure = "LoadBalancer" })
	r := Diff(a, b, config.CompareOptions{})
	if want := (Gap{Scope: "exposure", Path: "shop/shop/Deployment/worker", Kind: Changed, A: "-", B: "LoadBalancer"}); r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("iso = %v, gaps = %+v; want not iso, [%+v]", r.Iso, r.Gaps, want)
	}
}

func TestDiffPortsOnlyWithOption(t *testing.T) {
	b := shop(t)
	for i := range b.Services {
		if b.Services[i].Name == "api" {
			b.Services[i].Spec.Ports[0].Port = 80
		}
	}
	if r := Diff(build(shop(t)), build(b), config.CompareOptions{}); !r.Iso {
		t.Errorf("without ports: gaps = %+v, want iso", r.Gaps)
	}
	r := Diff(build(shop(t)), build(b), config.CompareOptions{Ports: true})
	want := Gap{Scope: "ports", Path: "shop/shop/Service/api", Kind: Changed, A: "8080", B: "80"}
	if r.Iso || !slices.Equal(r.Gaps, []Gap{want}) {
		t.Errorf("with ports: iso = %v, gaps = %+v; want [%+v]", r.Iso, r.Gaps, want)
	}
	// declaration order is not a difference
	c := model.Component{Ports: []int32{443, 80}}
	d := model.Component{Ports: []int32{80, 443}}
	if ports(c) != ports(d) {
		t.Errorf("ports(%v) = %q, ports(%v) = %q, want equal", c.Ports, ports(c), d.Ports, ports(d))
	}
}

func TestDiffAccept(t *testing.T) {
	b := shop(t)
	b.Deployments = slices.DeleteFunc(b.Deployments, func(d appsv1.Deployment) bool { return d.Name == "redis" })
	o := config.CompareOptions{Accept: []config.Accept{
		{Scope: "component", Path: "shop/shop/*/redis", Reason: "no cache in staging"},
	}}
	r := Diff(build(shop(t)), build(b), o)
	want := Gap{Scope: "component", Path: "shop/shop/Deployment/redis", Kind: MissingInB, Reason: "no cache in staging"}
	if !slices.Equal(r.Accepted, []Gap{want}) {
		t.Errorf("accepted = %+v, want [%+v]", r.Accepted, want)
	}
	// the scope keeps the edge gap of the same component
	if r.Iso || r.Summary["component"] != 0 || r.Summary["edge"] != 1 || hasGap(r, Gap{Scope: "component", Path: want.Path, Kind: MissingInB}) {
		t.Errorf("iso = %v, summary = %v, gaps = %+v; want only the edge gap", r.Iso, r.Summary, r.Gaps)
	}
	// * stops at /, and an edge path has one after the arrow
	o.Accept = append(o.Accept, config.Accept{Path: "shop/shop/Service/redis→*/*", Reason: "no cache in staging"})
	if r := Diff(build(shop(t)), build(b), o); !r.Iso || len(r.Gaps) != 0 || len(r.Summary) != 0 || len(r.Accepted) != 2 {
		t.Errorf("iso = %v, gaps = %+v, summary = %v, accepted = %d; want iso with 2 accepted", r.Iso, r.Gaps, r.Summary, len(r.Accepted))
	}
}
