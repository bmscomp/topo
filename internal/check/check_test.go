package check

import (
	"testing"

	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
	"github.com/bmscomp/topo/internal/topo"
)

func TestShopIsClean(t *testing.T) {
	s := topo.Build(testutil.LoadResources(t, "../../testdata/shop.yaml"), config.Default())
	if f := Run(s); len(f) != 0 {
		t.Errorf("findings = %+v, want none", f)
	}
}

func TestRules(t *testing.T) {
	s := model.Snapshot{Apps: []model.App{{
		Name: "web", Namespace: "shop",
		Components: []model.Component{
			{Kind: "Deployment", Name: "api", Namespace: "shop", Images: []string{"docker.io/library/nginx:latest", "ghcr.io/acme/side@sha256:ab"}},
			{Kind: "Deployment", Name: "old", Namespace: "shop", Images: []string{"busybox"}}, // a v0.3 snapshot may hold it unnormalized
			{Kind: "Service", Name: "api", Namespace: "shop"},
			{Kind: "Service", Name: "orphan", Namespace: "shop"},
			{Kind: "Service", Name: "payments", Namespace: "shop", Role: model.RoleExternal},
		},
		Edges: []model.Edge{
			{From: "Service/shop/api", To: "Deployment/shop/api", Type: model.EdgeSelects, ClosedPorts: []string{"9090"}},
			{From: "Ingress/shop/web", To: "Service/shop/gone", Type: model.EdgeRoutes, Dangling: true},
		},
	}}}
	want := []Finding{
		{Rule: "image-latest", App: "shop/web", Object: "Deployment/api", Detail: "docker.io/library/nginx:latest"},
		{Rule: "image-latest", App: "shop/web", Object: "Deployment/old", Detail: "docker.io/library/busybox:latest"},
		{Rule: "dangling-edge", App: "shop/web", Object: "Ingress/web", Detail: "routes to Service/shop/gone, which does not exist"},
		{Rule: "service-port-closed", App: "shop/web", Object: "Service/api", Detail: "targetPort 9090 is not a container port of Deployment/shop/api"},
		{Rule: "service-selects-nothing", App: "shop/web", Object: "Service/orphan", Detail: "its selector matches no workload"},
	}
	got := Run(s)
	if len(got) != len(want) {
		t.Fatalf("findings = %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
