package topo

import (
	"maps"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/kubectl-topo/internal/collect"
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
		"Service/shop/redis", "Service/shop/rabbitmq", "Service/shop/payments",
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

	// Without their own labels, Services, Ingresses and HPAs must still join via selector / backend / scaleTargetRef.
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	for i := range r.Services {
		if len(r.Services[i].Spec.Selector) > 0 { // a selector-less Service can only join by its own labels
			r.Services[i].Labels = nil
		}
	}
	for i := range r.Ingresses {
		r.Ingresses[i].Labels = nil
	}
	for i := range r.HPAs {
		r.HPAs[i].Labels = nil
	}
	apps = GroupApps(r, config.Default())
	if len(apps) != 1 || apps["shop/shop"] == nil {
		t.Fatalf("unlabeled joiners: apps = %v, want only shop/shop", slices.Sorted(maps.Keys(apps)))
	}
	if got := componentKeys(apps["shop/shop"]); !slices.Equal(got, want) {
		t.Errorf("unlabeled joiners: components =\n%v\nwant\n%v", got, want)
	}
}

func TestGroupKeyOrderBeatsLabelOverAnnotation(t *testing.T) {
	dep := func(name string) appsv1.Deployment {
		return appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "ns",
			Labels:      map[string]string{"app.kubernetes.io/name": name},
			Annotations: map[string]string{"meta.helm.sh/release-name": "shop"},
		}}
	}
	apps := GroupApps(collect.Resources{Deployments: []appsv1.Deployment{dep("api"), dep("worker")}}, config.Default())
	if got := slices.Sorted(maps.Keys(apps)); !slices.Equal(got, []string{"ns/shop"}) {
		t.Errorf("apps = %v, want [ns/shop]", got)
	}
}

func TestGroupDaemonSetReplicasIgnoreNodeCount(t *testing.T) {
	ds := appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "node-exporter", Namespace: "monitoring"},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 5},
	}
	app := GroupApps(collect.Resources{DaemonSets: []appsv1.DaemonSet{ds}}, config.Default())["monitoring/ns:monitoring"]
	if app == nil || len(app.Components) != 1 || app.Components[0].Replicas != 0 {
		t.Errorf("app = %+v, want one DaemonSet component with Replicas 0", app)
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

func TestGroupOperatorPods(t *testing.T) {
	apps := GroupApps(testutil.LoadResources(t, "../../testdata/operator.yaml"), config.Default())
	app := apps["kafka/strimzi-krafter"]
	if len(apps) != 1 || app == nil {
		t.Fatalf("apps = %v, want only kafka/strimzi-krafter", slices.Sorted(maps.Keys(apps)))
	}
	// the ReplicaSet-owned, bare and mirror pods must not show up
	if got, want := componentKeys(app), []string{"Service/kafka/krafter-kafka-brokers", "StrimziPodSet/kafka/krafter-brokers"}; !slices.Equal(got, want) {
		t.Errorf("components = %v, want %v", got, want)
	}
	i := slices.IndexFunc(app.Components, func(c model.Component) bool { return c.Key() == "StrimziPodSet/kafka/krafter-brokers" })
	if i < 0 {
		t.Fatal("no StrimziPodSet/kafka/krafter-brokers")
	}
	if c := app.Components[i]; c.Replicas != 2 || !slices.Equal(c.Images, []string{"quay.io/strimzi/kafka:1.2.0-kafka-4.3.1"}) {
		t.Errorf("krafter-brokers = %+v, want Replicas 2 and the kafka image", c)
	}
}
