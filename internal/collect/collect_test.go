package collect

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func meta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: "shop"}
}

func TestCollectLists(t *testing.T) {
	cs := fake.NewClientset(&appsv1.Deployment{ObjectMeta: meta("api")}, &corev1.Service{ObjectMeta: meta("api")})
	r, warnings, err := Collect(context.Background(), cs, "")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("err=%v warnings=%v", err, warnings)
	}
	if len(r.Deployments) != 1 || r.Deployments[0].Name != "api" {
		t.Errorf("Deployments = %v", r.Deployments)
	}
	if len(r.Services) != 1 || r.Services[0].Name != "api" {
		t.Errorf("Services = %v", r.Services)
	}
	if r.Version == "" {
		t.Error("Version is empty")
	}

	r, _, err = Collect(context.Background(), cs, "other")
	if err != nil || len(r.Deployments) != 0 || len(r.Services) != 0 {
		t.Errorf("namespace other: err=%v deployments=%d services=%d", err, len(r.Deployments), len(r.Services))
	}
}

func TestCollectNamespaceScopesNamespaceList(t *testing.T) {
	cs := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "misc"}})
	r, warnings, err := Collect(context.Background(), cs, "shop")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("err=%v warnings=%v", err, warnings)
	}
	if len(r.Namespaces) != 1 || r.Namespaces[0].Name != "shop" {
		t.Errorf("Namespaces = %v, want only shop", r.Namespaces)
	}
	_, warnings, err = Collect(context.Background(), cs, "nope")
	if err != nil || len(warnings) != 1 || warnings[0] != `namespace "nope" not found` {
		t.Errorf("err=%v warnings=%v, want namespace \"nope\" not found", err, warnings)
	}
}

func TestCollectForbiddenIsWarning(t *testing.T) {
	cs := fake.NewClientset(&networkingv1.Ingress{ObjectMeta: meta("web")})
	cs.PrependReactor("list", "ingresses", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, "", errors.New("rbac"))
	})
	r, warnings, err := Collect(context.Background(), cs, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Ingresses) != 0 {
		t.Errorf("Ingresses = %v", r.Ingresses)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "ingresses") {
		t.Errorf("warnings = %v", warnings)
	}
}

func forbid(cs *fake.Clientset, resource string) {
	cs.PrependReactor("list", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", errors.New("rbac"))
	})
}

// kinds are listed concurrently: warnings still come in kind order, whichever list answers first.
func TestCollectWarningsInKindOrder(t *testing.T) {
	for range 20 {
		cs := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}})
		for _, r := range []string{"networkpolicies", "nodes", "ingresses"} {
			forbid(cs, r)
		}
		_, warnings, err := Collect(context.Background(), cs, "nope")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, w := range warnings {
			got = append(got, strings.TrimSuffix(strings.Fields(w)[1], ":"))
		}
		if want := []string{"nodes", `"nope"`, "ingresses", "networkpolicies"}; !slices.Equal(got, want) {
			t.Fatalf("warnings = %q, want them for %v in that order", warnings, want)
		}
	}
}

func TestCollectHardErrorFails(t *testing.T) {
	cs := fake.NewClientset(&appsv1.Deployment{ObjectMeta: meta("api")})
	cs.PrependReactor("list", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	r, warnings, err := Collect(context.Background(), cs, "")
	if err == nil || err.Error() != "list services: connection refused" {
		t.Errorf("err = %v, want list services: connection refused", err)
	}
	if len(r.Deployments) != 0 || warnings != nil {
		t.Errorf("on error: deployments = %v, warnings = %v, want none", r.Deployments, warnings)
	}
}

func TestCollectSkipsCronJobOwnedJobs(t *testing.T) {
	owned := &batchv1.Job{ObjectMeta: meta("report-1")}
	owned.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: "report"}}
	cs := fake.NewClientset(owned, &batchv1.Job{ObjectMeta: meta("migrate")})
	r, _, err := Collect(context.Background(), cs, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Jobs) != 1 || r.Jobs[0].Name != "migrate" {
		t.Errorf("Jobs = %v", r.Jobs)
	}
}

func TestCollectPaginates(t *testing.T) {
	cs := fake.NewClientset()
	cs.PrependReactor("list", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		opts := a.(k8stesting.ListActionImpl).ListOptions
		if opts.Limit != 500 {
			t.Errorf("Limit = %d", opts.Limit)
		}
		if opts.Continue == "" {
			return true, &appsv1.DeploymentList{ListMeta: metav1.ListMeta{Continue: "page2"}, Items: []appsv1.Deployment{{ObjectMeta: meta("a")}}}, nil
		}
		return true, &appsv1.DeploymentList{Items: []appsv1.Deployment{{ObjectMeta: meta("b")}}}, nil
	})
	r, _, err := Collect(context.Background(), cs, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Deployments) != 2 || r.Deployments[1].Name != "b" {
		t.Errorf("Deployments = %v", r.Deployments)
	}
}

func TestCollectDoesNotListConfigMapsOrPVCs(t *testing.T) {
	cs := fake.NewClientset(&corev1.ConfigMap{ObjectMeta: meta("api-config"), Data: map[string]string{"k": "v"}})
	if _, _, err := Collect(context.Background(), cs, ""); err != nil {
		t.Fatal(err)
	}
	for _, a := range cs.Actions() {
		if a.GetVerb() == "list" && (a.GetResource().Resource == "configmaps" || a.GetResource().Resource == "persistentvolumeclaims") {
			t.Errorf("Collect listed %s", a.GetResource().Resource)
		}
	}
}

func ownedPod(name, kind string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: meta(name)}
	if kind != "" {
		p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: kind, Name: "owner", Controller: new(true)}}
	}
	return p
}

func TestOperatorOwned(t *testing.T) {
	notController := ownedPod("x", "StrimziPodSet")
	notController.OwnerReferences[0].Controller = nil
	succeeded := ownedPod("nightly-backup-x7k2p", "Workflow")
	succeeded.Status.Phase = corev1.PodSucceeded
	evicted := ownedPod("broker-2", "StrimziPodSet")
	evicted.Status.Phase = corev1.PodFailed
	for _, tc := range []struct {
		pod  *corev1.Pod
		want bool
	}{
		{ownedPod("broker", "StrimziPodSet"), true},
		{ownedPod("pg", "Cluster"), true},
		{ownedPod("api", "ReplicaSet"), false},
		{ownedPod("db-0", "StatefulSet"), false},
		{ownedPod("agent", "DaemonSet"), false},
		{ownedPod("migrate", "Job"), false},
		{ownedPod("etcd", "Node"), false},
		{ownedPod("debug", ""), false},
		{notController, false},
		{succeeded, false},
		{evicted, false},
	} {
		if got := OperatorOwned(*tc.pod); got != tc.want {
			t.Errorf("OperatorOwned(%s owned by %v) = %v, want %v", tc.pod.Name, tc.pod.OwnerReferences, got, tc.want)
		}
	}
}

func TestCollectKeepsOnlyOperatorPods(t *testing.T) {
	cs := fake.NewClientset(ownedPod("broker-0", "StrimziPodSet"), ownedPod("broker-1", "StrimziPodSet"),
		ownedPod("api-x", "ReplicaSet"), ownedPod("debug", ""), ownedPod("etcd", "Node"))
	r, _, err := Collect(context.Background(), cs, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range r.Pods {
		got = append(got, p.Name)
	}
	slices.Sort(got)
	if want := []string{"broker-0", "broker-1"}; !slices.Equal(got, want) {
		t.Errorf("Pods = %v, want %v", got, want)
	}
}
