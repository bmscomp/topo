package topo

import (
	"fmt"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
)

// largeCluster is n Deployments in 20 apps, each with a Service and an env var calling the next one's.
func largeCluster(n int) collect.Resources {
	var r collect.Resources
	for i := range n {
		name, next := fmt.Sprintf("svc-%d", i), fmt.Sprintf("svc-%d", (i+1)%n)
		m := metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{"app": fmt.Sprintf("app-%d", i%20), "pod": name}}
		r.Deployments = append(r.Deployments, appsv1.Deployment{ObjectMeta: m, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: m.Labels},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Image: "ghcr.io/acme/" + name + ":1",
				Env:   []corev1.EnvVar{{Name: "NEXT_URL", Value: "http://" + next + ":8080"}, {Name: "DB_HOST", Value: "postgres"}},
			}}},
		}}})
		r.Services = append(r.Services, corev1.Service{ObjectMeta: m, Spec: corev1.ServiceSpec{Selector: map[string]string{"pod": name}}})
	}
	return r
}

func BenchmarkBuild(b *testing.B) {
	r, cfg := largeCluster(2000), config.Default()
	for b.Loop() {
		Build(r, cfg)
	}
}
