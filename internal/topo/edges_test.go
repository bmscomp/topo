package topo

import (
	"maps"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
)

func edgeStrings(es []model.Edge) []string {
	var out []string
	for _, e := range es {
		s := e.From + "→" + e.To + " " + string(e.Type)
		if e.Inferred {
			s += " inferred"
		}
		if e.Dangling {
			s += " dangling"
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

func TestEdgesToMissingTargetsAreDangling(t *testing.T) {
	m := metav1.ObjectMeta{Name: "web", Namespace: "shop", Labels: map[string]string{"app": "shop"}}
	r := collect.Resources{
		Ingresses: []networkingv1.Ingress{{ObjectMeta: m, Spec: networkingv1.IngressSpec{
			DefaultBackend: &networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "gone"}},
		}}},
		HPAs: []autoscalingv2.HorizontalPodAutoscaler{{ObjectMeta: m, Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Rollout", Name: "web"},
		}}},
	}
	got := edgeStrings(shopEdges(t, r, config.Default()))
	want := []string{
		"HorizontalPodAutoscaler/shop/web→Rollout/shop/web scales dangling",
		"Ingress/shop/web→Service/shop/gone routes dangling",
	}
	if !slices.Equal(got, want) {
		t.Errorf("edges = %q, want %q", got, want)
	}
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

func TestEdgesBareNameEnv(t *testing.T) {
	for _, tc := range []struct {
		env, value, to string
		want           bool
	}{
		{"POSTGRES_DB", "kates", "kates", false}, // a setting that happens to equal a Service name
		{"POSTGRES_USER", "kates", "kates", false},
		{"APP_NAME", "api", "api", false},
		{"DB_HOST", "postgres", "postgres", true},
		{"KAFKA_BOOTSTRAP", "kafka", "kafka", true},
		{"X", "api:8080", "api", true}, // a port makes it a host whatever the env name
	} {
		r := testutil.LoadResources(t, "../../testdata/shop.yaml")
		for _, n := range []string{"kates", "kafka"} {
			r.Services = append(r.Services, corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "shop"}})
		}
		for i := range r.Deployments {
			if r.Deployments[i].Name == "worker" {
				ct := &r.Deployments[i].Spec.Template.Spec.Containers[0]
				ct.Env = append(ct.Env, corev1.EnvVar{Name: tc.env, Value: tc.value})
			}
		}
		edge := "Deployment/shop/worker→Service/shop/" + tc.to + " calls inferred"
		if got := slices.Contains(edgeStrings(shopEdges(t, r, config.Default())), edge); got != tc.want {
			t.Errorf("%s=%s: edge %s present = %v, want %v", tc.env, tc.value, edge, got, tc.want)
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

func TestEdgesNetworkPolicyPeers(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	nsLabels := func(name string, extra ...string) corev1.Namespace {
		l := map[string]string{"kubernetes.io/metadata.name": name}
		for i := 0; i < len(extra); i += 2 {
			l[extra[i]] = extra[i+1]
		}
		return corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: l}}
	}
	r.Namespaces = []corev1.Namespace{nsLabels("shop"), nsLabels("mon", "team", "obs")}
	prom := map[string]string{"app": "prometheus"}
	r.Deployments = append(r.Deployments, appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus", Namespace: "mon", Labels: prom},
		Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: prom}}},
	})
	sel := func(kv ...string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{kv[0]: kv[1]}}
	}
	name := func(n string) *metav1.LabelSelector { return sel("app.kubernetes.io/name", n) }
	r.NetworkPolicies = []networkingv1.NetworkPolicy{{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "shop"},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: *name("api"), Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{
			{NamespaceSelector: sel("team", "obs")},                                                        // every pod of mon
			{NamespaceSelector: sel("kubernetes.io/metadata.name", "shop"), PodSelector: name("frontend")}, // both: frontend in shop
			{NamespaceSelector: sel("team", "nope")},                                                       // no namespace
		}}}},
	}, {
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "shop"},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: *name("worker"), Egress: []networkingv1.NetworkPolicyEgressRule{{To: []networkingv1.NetworkPolicyPeer{
			{NamespaceSelector: sel("team", "obs"), PodSelector: sel("app", "prometheus")},
			{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}}, // not a workload: no edge
		}}}},
	}}
	var allows []string
	for _, a := range Build(r, config.Default()).Apps {
		for _, s := range edgeStrings(a.Edges) {
			if strings.HasSuffix(s, " allows") {
				allows = append(allows, s)
			}
		}
	}
	slices.Sort(allows)
	want := []string{
		"Deployment/mon/prometheus→Deployment/shop/api allows",
		"Deployment/shop/frontend→Deployment/shop/api allows",
		"Deployment/shop/worker→Deployment/mon/prometheus allows",
	}
	if !slices.Equal(allows, want) {
		t.Errorf("allows edges = %q\nwant %q", allows, want)
	}
}

func TestRefersTo(t *testing.T) {
	for _, tc := range []struct {
		name, text, from string
		want             bool
	}{
		{"postgres", "postgres", "shop", true},
		{"postgres", "postgres://postgres:5432/db", "shop", true},
		{"postgres", "user:pw@postgres:5432", "shop", true},
		{"postgres", "--db=postgres", "shop", true},
		{"postgres", "pg_isready -h postgres -p 5432", "shop", true},
		{"postgres", "postgres.shop", "other", true},
		{"postgres", "postgres.shop.svc.cluster.local:5432", "other", true},
		{"postgres", "postgres:5432", "other", false}, // a bare name does not resolve across namespaces
		{"postgres", "my-postgres", "shop", false},
		{"postgres", "postgres-replica:5432", "shop", false},
		{"postgres", "postgres.example.com", "shop", false},
		{"postgres", "https://partner.example.com/postgres/v1", "shop", false}, // a URL path segment is not a host
		{"postgres", "postgres://pg-main:5432/x", "shop", false},               // nor is a URL scheme
		{"postgres", "postgres://u:p@pg-main:5432/postgres", "shop", false},
		{"postgres", "/etc/postgres/postgres.conf", "shop", false},
		{"postgres", "http://postgres/health", "shop", true},
		{"kafka", "kafka:9092,zk:2181", "shop", true}, // comma-separated host lists
		{"zk", "kafka:9092,zk:2181", "shop", true},
		{"postgres", "redis.shop:6379,postgres.shop.svc:5432", "other", true},
		{"redis", "redis.shop:6379,postgres.shop.svc:5432", "other", true},
		{"redis", `["redis:6379"]`, "shop", true}, // quoted values
		{"zk", `BOOTSTRAP="kafka:9092,zk:2181"`, "shop", true},
		{"postgres", "HOSTS='postgres'", "shop", true},
		{"kafka", "notkafka:9092,zk:2181", "shop", false},
		{"postgres", `"postgres://pg-main:5432/x"`, "shop", false},
	} {
		if got := refersTo(tc.text, tc.from, tc.name, "shop"); got != tc.want {
			t.Errorf("refersTo(%q, %s from %s) = %v, want %v", tc.text, tc.name, tc.from, got, tc.want)
		}
	}
}

// A policy letting a set of pods reach each other must not draw an edge from a workload to itself.
func TestEdgesNetworkPolicyNoSelfAllows(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	sel := &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "api"}}
	r.NetworkPolicies = []networkingv1.NetworkPolicy{{
		ObjectMeta: metav1.ObjectMeta{Name: "api-peers", Namespace: "shop"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: *sel,
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: sel}}}},
		},
	}}
	for _, s := range edgeStrings(shopEdges(t, r, config.Default())) {
		if strings.HasSuffix(s, " allows") {
			t.Errorf("unexpected allows edge %s", s)
		}
	}
}

func TestEdgesSelectsClosedPorts(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	for i := range r.Services {
		s := &r.Services[i]
		switch s.Name {
		case "api":
			s.Spec.Ports[0].TargetPort = intstr.FromInt32(9090) // api listens on 8080
		case "frontend":
			s.Spec.Ports[0].TargetPort = intstr.FromString("http") // frontend's port 80 has no name
		case "postgres":
			s.Spec.Ports[0].TargetPort = intstr.IntOrString{} // unset: the Service port, 5432, which is open
		case "redis":
			s.Spec.Ports[0].TargetPort = intstr.FromInt32(1)
		}
	}
	for i := range r.Deployments {
		if r.Deployments[i].Name == "redis" { // declares no port: nothing to check against
			r.Deployments[i].Spec.Template.Spec.Containers[0].Ports = nil
		}
	}
	closed := map[string][]string{}
	for _, e := range shopEdges(t, r, config.Default()) {
		if e.Type == model.EdgeSelects && e.ClosedPorts != nil {
			closed[e.From] = e.ClosedPorts
		}
	}
	want := map[string][]string{"Service/shop/api": {"9090"}, "Service/shop/frontend": {"http"}}
	if !maps.EqualFunc(closed, want, slices.Equal) {
		t.Errorf("closed ports = %v, want %v", closed, want)
	}

	// naming frontend's container port opens it
	for i := range r.Deployments {
		if r.Deployments[i].Name == "frontend" {
			r.Deployments[i].Spec.Template.Spec.Containers[0].Ports[0].Name = "http"
		}
	}
	for _, e := range shopEdges(t, r, config.Default()) {
		if e.From == "Service/shop/frontend" && e.ClosedPorts != nil {
			t.Errorf("named port http: closed ports = %v, want none", e.ClosedPorts)
		}
	}
}
