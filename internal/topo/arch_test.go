package topo

import (
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/kubectl-topo/internal/collect"
	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/testutil"
)

func shopApp(t *testing.T, r collect.Resources) model.App {
	t.Helper()
	s := Build(r, config.Default())
	i := slices.IndexFunc(s.Apps, func(a model.App) bool { return a.Namespace == "shop" && a.Name == "shop" })
	if i < 0 {
		t.Fatal("no shop/shop app")
	}
	return s.Apps[i]
}

func byKey(app model.App) map[string]model.Component {
	m := map[string]model.Component{}
	for _, c := range app.Components {
		m[c.Key()] = c
	}
	return m
}

func TestRolesShop(t *testing.T) {
	cs := byKey(shopApp(t, testutil.LoadResources(t, "../../testdata/shop.yaml")))
	for key, want := range map[string]model.Role{
		"Deployment/shop/frontend":        model.RoleFrontend,
		"Deployment/shop/api":             model.RoleBackend,
		"StatefulSet/shop/postgres":       model.RoleDatabase,
		"Deployment/shop/redis":           model.RoleCache,
		"StatefulSet/shop/rabbitmq":       model.RoleQueue,
		"Deployment/shop/worker":          model.RoleWorker,
		"CronJob/shop/report":             model.RoleJob,
		"Service/shop/payments":           model.RoleExternal,
		"ConfigMap/shop/api-config":       model.RoleConfig,
		"Secret/shop/api-db":              model.RoleConfig,
		"PersistentVolumeClaim/shop/data": model.RoleStorage,
	} {
		if got := cs[key].Role; got != want {
			t.Errorf("%s role = %q, want %q", key, got, want)
		}
	}
	for key, want := range map[string]string{
		"Deployment/shop/frontend": "ingress",
		"Service/shop/frontend":    "ingress",
		"Deployment/shop/api":      "",
	} {
		if got := cs[key].Exposure; got != want {
			t.Errorf("%s exposure = %q, want %q", key, got, want)
		}
	}
}

func TestRolesExposedByServiceType(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	for i := range r.Services {
		if r.Services[i].Name == "api" {
			r.Services[i].Spec.Type = corev1.ServiceTypeNodePort
		}
	}
	if c := byKey(shopApp(t, r))["Deployment/shop/api"]; c.Role != model.RoleEntrypoint || c.Exposure != "NodePort" {
		t.Errorf("api role/exposure = %q/%q, want entrypoint/NodePort", c.Role, c.Exposure)
	}
}

func TestPatternShop(t *testing.T) {
	if got := shopApp(t, testutil.LoadResources(t, "../../testdata/shop.yaml")).Pattern; got != "event-driven" {
		t.Errorf("pattern = %q, want event-driven", got)
	}
}

func TestPatternMonolith(t *testing.T) {
	r := collect.Resources{Deployments: []appsv1.Deployment{{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "solo"}}}}
	s := Build(r, config.Default())
	if len(s.Apps) != 1 || s.Apps[0].Pattern != "monolith" {
		t.Errorf("apps = %+v, want one monolith", s.Apps)
	}
}

func TestPatternNTier(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	r.Deployments = slices.DeleteFunc(r.Deployments, func(d appsv1.Deployment) bool { return d.Name == "worker" })
	r.StatefulSets = slices.DeleteFunc(r.StatefulSets, func(s appsv1.StatefulSet) bool { return s.Name == "rabbitmq" })
	r.Services = slices.DeleteFunc(r.Services, func(s corev1.Service) bool { return s.Name == "rabbitmq" })
	if got := shopApp(t, r).Pattern; got != "n-tier" {
		t.Errorf("pattern = %q, want n-tier", got)
	}
}

func TestPatternMicroservices(t *testing.T) {
	var app model.App
	for _, n := range []string{"a", "b", "c", "d"} {
		app.Components = append(app.Components,
			model.Component{Kind: "Deployment", Name: n, Namespace: "m", Role: model.RoleBackend},
			model.Component{Kind: "Service", Name: n, Namespace: "m"})
		app.Edges = append(app.Edges, model.Edge{From: "Service/m/" + n, To: "Deployment/m/" + n, Type: model.EdgeSelects})
	}
	for _, c := range [][2]string{{"a", "b"}, {"b", "c"}, {"c", "d"}} {
		app.Edges = append(app.Edges, model.Edge{From: "Deployment/m/" + c[0], To: "Service/m/" + c[1], Type: model.EdgeCalls, Inferred: true})
	}
	if got := Pattern(app); got != "microservices" {
		t.Errorf("pattern = %q, want microservices", got)
	}
	app.Edges = app.Edges[:len(app.Edges)-1] // only 2 calls between services left
	if got := Pattern(app); got != "custom" {
		t.Errorf("with 2 calls: pattern = %q, want custom", got)
	}
}
