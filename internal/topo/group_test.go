package topo

import (
	"maps"
	"slices"
	"testing"

	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/testutil"
)

func componentKeys(a *model.App) []string {
	var ks []string
	for _, c := range a.Components {
		ks = append(ks, c.Key())
	}
	slices.Sort(ks)
	return ks
}

func TestGroupShop(t *testing.T) {
	apps := GroupApps(testutil.LoadResources(t, "../../testdata/shop.yaml"), config.Default())
	app := apps["shop/shop"]
	if len(apps) != 1 || app == nil {
		t.Fatalf("apps = %v, want only shop/shop", slices.Sorted(maps.Keys(apps)))
	}
	if app.Name != "shop" || app.Namespace != "shop" {
		t.Errorf("app = %s/%s, want shop/shop", app.Namespace, app.Name)
	}
	want := []string{
		"Deployment/shop/frontend", "Deployment/shop/api", "StatefulSet/shop/postgres",
		"Deployment/shop/redis", "Deployment/shop/worker", "StatefulSet/shop/rabbitmq",
		"CronJob/shop/report",
		"Service/shop/frontend", "Service/shop/api", "Service/shop/postgres",
		"Service/shop/redis", "Service/shop/rabbitmq",
		"Ingress/shop/web", "ConfigMap/shop/api-config", "Secret/shop/api-db",
		"PersistentVolumeClaim/shop/data", "HorizontalPodAutoscaler/shop/api",
	}
	slices.Sort(want)
	if got := componentKeys(app); !slices.Equal(got, want) {
		t.Errorf("components =\n%v\nwant\n%v", got, want)
	}
	i := slices.IndexFunc(app.Components, func(c model.Component) bool { return c.Key() == "Deployment/shop/api" })
	if i < 0 {
		t.Fatal("no Deployment/shop/api")
	}
	if got := app.Components[i].Images; !slices.Equal(got, []string{"ghcr.io/acme/api:2.1"}) {
		t.Errorf("api images = %v", got)
	}
}

func TestGroupUnlabeledFallsBackToNamespace(t *testing.T) {
	apps := GroupApps(testutil.LoadResources(t, "../../testdata/unlabeled.yaml"), config.Default())
	if len(apps) != 1 || apps["misc/ns:misc"] == nil {
		t.Fatalf("apps = %v, want only misc/ns:misc (kube-system excluded)", slices.Sorted(maps.Keys(apps)))
	}
	if got := componentKeys(apps["misc/ns:misc"]); !slices.Equal(got, []string{"Deployment/misc/lonely"}) {
		t.Errorf("components = %v", got)
	}
}
