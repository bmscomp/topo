package topo

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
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

func TestPatternTwoTier(t *testing.T) {
	app := model.App{Components: []model.Component{
		{Kind: "Deployment", Name: "web", Namespace: "p", Role: model.RoleEntrypoint, Exposure: "NodePort"},
		{Kind: "StatefulSet", Name: "postgres", Namespace: "p", Role: model.RoleDatabase},
	}}
	if got := Pattern(app); got != "n-tier" {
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

// buildYAML builds a Snapshot from an inline multi-document manifest and indexes components across apps.
func buildYAML(t *testing.T, manifest string) map[string]model.Component {
	t.Helper()
	path := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	m := map[string]model.Component{}
	for _, a := range Build(testutil.LoadResources(t, path), config.Default()).Apps {
		maps.Copy(m, byKey(a))
	}
	return m
}

func TestRolesIngressFanOut(t *testing.T) {
	var docs []string
	for _, n := range []string{"web", "api"} {
		docs = append(docs, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: `+n+`, namespace: p, labels: {app.kubernetes.io/name: `+n+`}}
spec:
  selector: {matchLabels: {app: `+n+`}}
  template:
    metadata: {labels: {app: `+n+`}}
    spec: {containers: [{name: c, image: ghcr.io/x/`+n+`:1}]}
---
apiVersion: v1
kind: Service
metadata: {name: `+n+`, namespace: p}
spec: {selector: {app: `+n+`}, ports: [{port: 80}]}`)
	}
	docs = append(docs, `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: main, namespace: p}
spec:
  rules:
  - http:
      paths:
      - {path: /, pathType: Prefix, backend: {service: {name: web, port: {number: 80}}}}
      - {path: /api, pathType: Prefix, backend: {service: {name: api, port: {number: 80}}}}`)
	cs := buildYAML(t, strings.Join(docs, "\n---"))
	for _, n := range []string{"web", "api"} {
		if c := cs["Deployment/p/"+n]; c.Role != model.RoleEntrypoint || c.Exposure != "ingress" {
			t.Errorf("%s role/exposure = %q/%q, want entrypoint/ingress", n, c.Role, c.Exposure)
		}
		if c := cs["Service/p/"+n]; c.Exposure != "ingress" {
			t.Errorf("Service %s exposure = %q, want ingress", n, c.Exposure)
		}
	}
}

func TestRolesIgnoreInitContainerImage(t *testing.T) {
	cs := buildYAML(t, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: p}
spec:
  selector: {matchLabels: {app: api}}
  template:
    metadata: {labels: {app: api}}
    spec:
      initContainers: [{name: wait-db, image: postgres:16-alpine}]
      containers: [{name: api, image: ghcr.io/x/api:1}, {name: exporter, image: oliver006/redis_exporter:v1}]
---
apiVersion: v1
kind: Service
metadata: {name: api, namespace: p}
spec: {selector: {app: api}}`)
	c := cs["Deployment/p/api"]
	if c.Role != model.RoleBackend {
		t.Errorf("role = %q, want backend", c.Role)
	}
	if len(c.Images) == 0 || c.Images[0] != "ghcr.io/x/api:1" {
		t.Errorf("images = %v, want main container first", c.Images)
	}
}

func TestRolesServiceWithSelectorNotExternal(t *testing.T) {
	cs := buildYAML(t, `
apiVersion: v1
kind: Service
metadata: {name: pg-rw, namespace: p, labels: {app.kubernetes.io/part-of: x}}
spec: {selector: {cnpg.io/cluster: pg}}
---
apiVersion: v1
kind: Service
metadata: {name: ext, namespace: p, labels: {app.kubernetes.io/part-of: x}}
spec: {type: ExternalName, externalName: db.example.com}`)
	if got := cs["Service/p/pg-rw"].Role; got != "" {
		t.Errorf("pg-rw role = %q, want \"\" (has a selector)", got)
	}
	if got := cs["Service/p/ext"].Role; got != model.RoleExternal {
		t.Errorf("ext role = %q, want external", got)
	}
}

// Kubernetes ignores the selector of an ExternalName Service, so it neither selects pods nor joins their app.
func TestExternalNameServiceIgnoresSelector(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(path, []byte(`
apiVersion: apps/v1
kind: Deployment
metadata: {name: db, namespace: p, labels: {app.kubernetes.io/part-of: x}}
spec:
  selector: {matchLabels: {app: db}}
  template:
    metadata: {labels: {app: db}}
    spec: {containers: [{name: db, image: postgres:16}]}
---
apiVersion: v1
kind: Service
metadata: {name: ext, namespace: p, labels: {app.kubernetes.io/part-of: other}}
spec: {type: ExternalName, externalName: db.example.com, selector: {app: db}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, a := range Build(testutil.LoadResources(t, path), config.Default()).Apps {
		for _, e := range a.Edges {
			if e.From == "Service/p/ext" {
				t.Errorf("unexpected edge %+v", e)
			}
		}
		if c, ok := byKey(a)["Service/p/ext"]; ok {
			if c.Role != model.RoleExternal {
				t.Errorf("ext role = %q, want external", c.Role)
			}
			if a.Name != "other" {
				t.Errorf("ext in app %q, want its own label other", a.Name)
			}
		}
	}
}

// Kafka Connect images carry the Kafka version in their tag; only the repository says what runs.
func TestRolesIgnoreImageTag(t *testing.T) {
	cs := buildYAML(t, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: connect, namespace: p}
spec:
  selector: {matchLabels: {app: connect}}
  template:
    metadata: {labels: {app: connect}}
    spec:
      containers: [{name: connect, image: ghcr.io/acme/connect:3.6.2-kafka-4.3.1}]
---
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: kafka, namespace: p}
spec:
  selector: {matchLabels: {app: kafka}}
  template:
    metadata: {labels: {app: kafka}}
    spec:
      containers: [{name: kafka, image: quay.io/strimzi/kafka:1.2.0-kafka-4.3.1}]`)
	if r := cs["Deployment/p/connect"].Role; r != model.RoleWorker {
		t.Errorf("connect role = %q, want worker (tag must not match)", r)
	}
	if r := cs["StatefulSet/p/kafka"].Role; r != model.RoleQueue {
		t.Errorf("kafka role = %q, want queue", r)
	}
}
