package topo

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
)

func TestBuildSorted(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	r.Deployments = append(r.Deployments, testutil.LoadResources(t, "../../testdata/unlabeled.yaml").Deployments...)
	r.Version = "v1.31.0"
	s := Build(r, config.Default())
	var got []string
	for _, a := range s.Apps {
		got = append(got, a.Namespace+"/"+a.Name)
		if !slices.IsSortedFunc(a.Components, func(x, y model.Component) int { return cmp.Compare(x.Key(), y.Key()) }) {
			t.Errorf("%s components not sorted by Key", a.Name)
		}
	}
	if want := []string{"misc/ns:misc", "shop/shop"}; !slices.Equal(got, want) {
		t.Errorf("apps = %v, want %v", got, want)
	}
	if s.Cluster.Version != "v1.31.0" {
		t.Errorf("version = %q", s.Cluster.Version)
	}
}

func TestBuildNodes(t *testing.T) {
	n := corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cp", Labels: map[string]string{
			"node-role.kubernetes.io/control-plane": "",
			"kubernetes.io/arch":                    "arm64",
			"kubernetes.io/os":                      "linux",
		}},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.31.0"},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	r := collect.Resources{Nodes: []corev1.Node{n}, Namespaces: []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "default"}}}}
	s := Build(r, config.Default())
	want := model.Node{Name: "cp", Role: "control-plane", Arch: "arm64", OS: "linux", KubeletVersion: "v1.31.0", Ready: true}
	if !slices.Equal(s.Cluster.Nodes, []model.Node{want}) {
		t.Errorf("nodes = %+v, want [%+v]", s.Cluster.Nodes, want)
	}
	if !slices.Equal(s.Cluster.Namespaces, []string{"default"}) {
		t.Errorf("namespaces = %v", s.Cluster.Namespaces)
	}
}

// Empty lists marshal as [] so jq '.apps[]' and the like work on any cluster.
func TestBuildEmptyListsMarshalAsArrays(t *testing.T) {
	for name, tc := range map[string]struct {
		r    collect.Resources
		want []string
	}{
		"empty cluster": {collect.Resources{}, []string{`"nodes":[]`, `"namespaces":[]`, `"apps":[]`, `"warnings":[]`}},
		// lonely has no ports and no Service, so no edges
		"unlabeled": {testutil.LoadResources(t, "../../testdata/unlabeled.yaml"), []string{`"ports":[]`, `"edges":[]`}},
		"shop":      {testutil.LoadResources(t, "../../testdata/shop.yaml"), []string{`"images":[]`}}, // Services, Ingress, ConfigMap
	} {
		b, err := json.Marshal(Build(tc.r, config.Default()))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s: json lacks %s: %s", name, want, b)
			}
		}
	}
}

// tenants is n namespaces holding the same 10 apps (a Deployment, its Service and a
// NetworkPolicy), calling each other by bare Service name: names repeat across namespaces.
func tenants(n int) collect.Resources {
	var r collect.Resources
	for i := range n {
		ns := "tenant-" + strconv.Itoa(i)
		for _, name := range []string{"api", "web", "db", "redis", "worker", "auth", "cart", "search", "mail", "queue"} {
			l := map[string]string{"app": name}
			env := []corev1.EnvVar{{Value: "http://api:8080"}, {Value: "redis://redis:6379"}, {Value: "postgres://db:5432/x"}}
			r.Deployments = append(r.Deployments, appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: l},
				Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: l},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Image: name, Env: env}}},
				}},
			})
			r.Services = append(r.Services, corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.ServiceSpec{Selector: l}})
			sel := metav1.LabelSelector{MatchLabels: l}
			r.NetworkPolicies = append(r.NetworkPolicies, networkingv1.NetworkPolicy{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec: networkingv1.NetworkPolicySpec{
					PodSelector: sel,
					Ingress:     []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &sel}}}},
				},
			})
		}
	}
	return r
}

// Build once rescanned the whole cluster per app, so doubling the cluster quadrupled its cost.
func TestBuildScalesLinearly(t *testing.T) {
	allocs := func(n int) float64 {
		r := tenants(n)
		return testing.AllocsPerRun(1, func() { Build(r, config.Default()) })
	}
	if small, big := allocs(20), allocs(40); big > 2.5*small {
		t.Errorf("Build allocs = %v for 20 namespaces, %v for 40: want about twice, not four times", small, big)
	}
}

func TestBuildEdgesCrossNamespace(t *testing.T) {
	r := tenants(2)
	r.Deployments[0].Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Value: "http://db.tenant-1:5432"}}
	// tenants' own policies only allow each workload to itself, which draws no edge; db accepting api does
	app := func(n string) metav1.LabelSelector {
		return metav1.LabelSelector{MatchLabels: map[string]string{"app": n}}
	}
	api := app("api")
	r.NetworkPolicies = append(r.NetworkPolicies, networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "db-from-api", Namespace: "tenant-0"},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: app("db"),
			Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &api}}}}},
	})
	var got []string
	for _, a := range Build(r, config.Default()).Apps {
		if a.Namespace == "tenant-0" && a.Name == "api" {
			got = edgeStrings(a.Edges)
		}
	}
	want := []string{
		"Deployment/tenant-0/api→Deployment/tenant-0/db allows",
		"Deployment/tenant-0/api→Service/tenant-1/db calls inferred",
		"Service/tenant-0/api→Deployment/tenant-0/api selects",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tenant-0/api edges = %v, want %v", got, want)
	}
}

// Every cluster has the API server's Service default/kubernetes; it is not an app and not a call target.
func TestBuildSkipsAPIServerService(t *testing.T) {
	op := appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "operator", Namespace: "default"}}
	op.Spec.Template.Spec.Containers = []corev1.Container{{Name: "op", Image: "op:1",
		Env: []corev1.EnvVar{{Name: "API", Value: "https://kubernetes.default.svc"}}}}
	r := collect.Resources{
		Deployments: []appsv1.Deployment{op},
		Services:    []corev1.Service{{ObjectMeta: metav1.ObjectMeta{Name: "kubernetes", Namespace: "default"}}},
	}
	s := Build(r, config.Default())
	for _, a := range s.Apps {
		for _, c := range a.Components {
			if c.Kind == "Service" {
				t.Errorf("app %s has component %s", a.Name, c.Key())
			}
		}
		for _, e := range a.Edges {
			t.Errorf("app %s has edge %+v", a.Name, e)
		}
	}
	if len(r.Services) != 1 {
		t.Errorf("Build changed the caller's Services: %d left", len(r.Services))
	}
}

func TestBuildOperatorPods(t *testing.T) {
	s := Build(testutil.LoadResources(t, "../../testdata/operator.yaml"), config.Default())
	i := slices.IndexFunc(s.Apps, func(a model.App) bool { return a.Namespace == "kafka" && a.Name == "strimzi-krafter" })
	if i < 0 {
		t.Fatalf("no app kafka/strimzi-krafter in %+v", s.Apps)
	}
	app := s.Apps[i]
	const set = "StrimziPodSet/kafka/krafter-brokers"
	j := slices.IndexFunc(app.Components, func(c model.Component) bool { return c.Key() == set })
	if j < 0 || app.Components[j].Role != model.RoleQueue {
		t.Errorf("components = %+v, want %s with role queue", app.Components, set)
	}
	if want := "Service/kafka/krafter-kafka-brokers→" + set + " selects"; !slices.Contains(edgeStrings(app.Edges), want) {
		t.Errorf("edges = %+v, want %+v", app.Edges, want)
	}
}

func TestBuildOperatorPodsSelectOnSharedLabelsOnly(t *testing.T) {
	pod := func(name, role string) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "db",
			Labels:          map[string]string{"cnpg.io/cluster": "pg", "cnpg.io/instanceRole": role},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "postgresql.cnpg.io/v1", Kind: "Cluster", Name: "pg", Controller: new(true)}},
		}}
	}
	svc := func(name string, selector map[string]string) corev1.Service {
		return corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "db"}, Spec: corev1.ServiceSpec{Selector: selector}}
	}
	r := collect.Resources{
		Pods: []corev1.Pod{pod("pg-1", "primary"), pod("pg-2", "replica")},
		Services: []corev1.Service{
			svc("pg-rw", map[string]string{"cnpg.io/cluster": "pg", "cnpg.io/instanceRole": "primary"}),
			svc("pg-any", map[string]string{"cnpg.io/cluster": "pg"}),
		},
	}
	var got []model.Edge
	for _, a := range Build(r, config.Default()).Apps {
		got = append(got, a.Edges...)
	}
	if want := []string{"Service/db/pg-any→Cluster/db/pg selects"}; !slices.Equal(edgeStrings(got), want) {
		t.Errorf("edges = %+v, want %+v", got, want)
	}
	if r.Pods[0].Labels["cnpg.io/instanceRole"] != "primary" {
		t.Errorf("Build changed the caller's pod labels: %v", r.Pods[0].Labels)
	}
}

func TestBuildCustomResources(t *testing.T) {
	s := Build(testutil.LoadResources(t, "../../testdata/crds.yaml"), config.Default())
	if len(s.Apps) != 1 || s.Apps[0].Name != "store" {
		t.Fatalf("apps = %+v, want one app store", s.Apps)
	}
	app := s.Apps[0]
	var comps []string
	for _, c := range app.Components {
		comps = append(comps, c.Kind+"/"+c.Name+" "+string(c.Role)+" "+c.Exposure+" "+strings.Join(c.Images, ","))
	}
	want := []string{
		"GRPCRoute/store-grpc   ",
		"HTTPRoute/store-web   ",
		"HorizontalPodAutoscaler/checkout   ",
		// the default-container annotation makes checkout, not the envoy sidecar, the main image: entrypoint, not frontend
		"Rollout/checkout entrypoint gateway ghcr.io/acme/checkout:1.4,docker.io/envoyproxy/envoy:v1.31",
		"Service/checkout  gateway ",
	}
	if !slices.Equal(comps, want) {
		t.Errorf("components =\n%q\nwant\n%q", comps, want)
	}
	wantEdges := []string{
		"GRPCRoute/store/store-grpc→Service/store/checkout routes",
		"HTTPRoute/store/store-web→Service/store/checkout routes",
		"HTTPRoute/store/store-web→Service/store/legacy routes dangling",
		"HorizontalPodAutoscaler/store/checkout→Rollout/store/checkout scales",
		"Service/store/checkout→Rollout/store/checkout selects",
	}
	if got := edgeStrings(app.Edges); !slices.Equal(got, wantEdges) {
		t.Errorf("edges =\n%q\nwant\n%q", got, wantEdges)
	}
	if r := app.Components[3].Replicas; r != 3 {
		t.Errorf("Rollout replicas = %d, want 3", r)
	}
}
