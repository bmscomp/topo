package topo

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/kubectl-topo/internal/collect"
	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/testutil"
)

func edgeStrings(es []model.Edge) []string {
	var out []string
	for _, e := range es {
		s := e.From + "→" + e.To + " " + string(e.Type)
		if e.Inferred {
			s += " inferred"
		}
		out = append(out, s)
	}
	return out
}

func shopEdges(t *testing.T, r collect.Resources, cfg config.Config) []model.Edge {
	t.Helper()
	app := GroupApps(r, cfg)["shop/shop"]
	if app == nil {
		t.Fatal("no shop/shop app")
	}
	return Edges(app, r, cfg)
}

func TestEdgesShop(t *testing.T) {
	edges := shopEdges(t, testutil.LoadResources(t, "../../testdata/shop.yaml"), config.Default())
	got := edgeStrings(edges)
	want := []string{
		"Ingress/shop/web→Service/shop/frontend routes",
		"Service/shop/frontend→Deployment/shop/frontend selects",
		"Service/shop/api→Deployment/shop/api selects",
		"Service/shop/postgres→StatefulSet/shop/postgres selects",
		"Service/shop/redis→Deployment/shop/redis selects",
		"Service/shop/rabbitmq→StatefulSet/shop/rabbitmq selects",
		"Deployment/shop/api→ConfigMap/shop/api-config mounts",
		"Deployment/shop/api→Secret/shop/api-db mounts",
		"StatefulSet/shop/postgres→PersistentVolumeClaim/shop/data mounts",
		"HorizontalPodAutoscaler/shop/api→Deployment/shop/api scales",
		"Deployment/shop/api→Service/shop/postgres calls inferred",
		"Deployment/shop/api→Service/shop/redis calls inferred",
		"Deployment/shop/worker→Service/shop/rabbitmq calls inferred",
		"Deployment/shop/api→Service/shop/payments calls inferred",
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing edge %s", w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("edges =\n%s\nwant exactly the %d above", strings.Join(got, "\n"), len(want))
	}
	for _, e := range edges {
		if e.From == "Service/shop/payments" && e.Type == model.EdgeSelects {
			t.Errorf("selector-less Service payments has a selects edge: %+v", e)
		}
	}
	for i := 1; i < len(edges); i++ {
		a, b := edges[i-1], edges[i]
		if a.From > b.From || a.From == b.From && (a.To > b.To || a.To == b.To && a.Type >= b.Type) {
			t.Errorf("not sorted or not deduplicated at %d: %v then %v", i, a, b)
		}
	}
}

func TestEdgesInferOff(t *testing.T) {
	cfg := config.Default()
	cfg.InferCalls = false
	edges := shopEdges(t, testutil.LoadResources(t, "../../testdata/shop.yaml"), cfg)
	if len(edges) == 0 {
		t.Fatal("no edges at all")
	}
	for _, e := range edges {
		if e.Type == model.EdgeCalls {
			t.Errorf("calls edge with InferCalls=false: %+v", e)
		}
	}
}

func TestEdgesNoSelfCalls(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	for i := range r.Deployments {
		ct := &r.Deployments[i].Spec.Template.Spec.Containers[0]
		switch r.Deployments[i].Name {
		case "api":
			ct.Env = append(ct.Env, corev1.EnvVar{Name: "OTEL_SERVICE_NAME", Value: "api"})
		case "redis":
			ct.Args = append(ct.Args, "/usr/local/etc/redis/redis.conf")
		}
	}
	for i := range r.StatefulSets {
		if r.StatefulSets[i].Name == "postgres" {
			ct := &r.StatefulSets[i].Spec.Template.Spec.Containers[0]
			ct.Env = append(ct.Env, corev1.EnvVar{Name: "POSTGRES_USER", Value: "postgres"})
		}
	}
	for _, s := range edgeStrings(shopEdges(t, r, config.Default())) {
		for _, self := range []string{
			"Deployment/shop/api→Service/shop/api calls inferred",
			"StatefulSet/shop/postgres→Service/shop/postgres calls inferred",
			"Deployment/shop/redis→Service/shop/redis calls inferred",
		} {
			if s == self {
				t.Errorf("self-call edge %s", s)
			}
		}
	}
}

func TestEdgesNetworkPolicyAllows(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	name := func(n string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": n}}
	}
	r.NetworkPolicies = []networkingv1.NetworkPolicy{{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "shop"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: *name("api"),
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: name("frontend")}}}},
		},
	}}
	var allows []string
	for _, s := range edgeStrings(shopEdges(t, r, config.Default())) {
		if strings.HasSuffix(s, " allows") {
			allows = append(allows, s)
		}
	}
	if want := []string{"Deployment/shop/frontend→Deployment/shop/api allows"}; !slices.Equal(allows, want) {
		t.Errorf("allows edges = %v, want %v", allows, want)
	}
}

// Build calls Edges once per app, so scanning every cluster policy per app is cubic on multi-tenant clusters.
func TestEdgesSkipsForeignNetworkPolicies(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	app := GroupApps(r, config.Default())["shop/shop"]
	base := testing.AllocsPerRun(10, func() { Edges(app, r, config.Default()) })
	sel := &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "api"}}
	for i := range 100 {
		r.NetworkPolicies = append(r.NetworkPolicies, networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "np", Namespace: "tenant-" + strconv.Itoa(i)},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: *sel,
				Ingress:     []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: sel}}}},
			},
		})
	}
	// Slack absorbs the race runtime's own allocation noise; evaluating the 100 policies costs ~2200.
	if got := testing.AllocsPerRun(10, func() { Edges(app, r, config.Default()) }); got > base+100 {
		t.Errorf("Edges allocs = %v with 100 policies in other namespaces, want <= %v: foreign policies are evaluated", got, base+100)
	}
}

func TestRefersTo(t *testing.T) {
	for _, tc := range []struct {
		text, from string
		want       bool
	}{
		{"postgres", "shop", true},
		{"postgres://postgres:5432/db", "shop", true},
		{"user:pw@postgres:5432", "shop", true},
		{"--db=postgres", "shop", true},
		{"pg_isready -h postgres -p 5432", "shop", true},
		{"postgres.shop", "other", true},
		{"postgres.shop.svc.cluster.local:5432", "other", true},
		{"postgres:5432", "other", false}, // a bare name does not resolve across namespaces
		{"my-postgres", "shop", false},
		{"postgres-replica:5432", "shop", false},
		{"postgres.example.com", "shop", false},
	} {
		if got := refersTo(tc.text, tc.from, "postgres", "shop"); got != tc.want {
			t.Errorf("refersTo(%q from %s) = %v, want %v", tc.text, tc.from, got, tc.want)
		}
	}
}
