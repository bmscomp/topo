// Package collect reads the cluster resources kubectl-topo needs.
package collect

import (
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

// Resources is everything collected from one cluster.
type Resources struct {
	Version         string
	Context         string
	Nodes           []corev1.Node
	Namespaces      []corev1.Namespace
	Deployments     []appsv1.Deployment
	StatefulSets    []appsv1.StatefulSet
	DaemonSets      []appsv1.DaemonSet
	CronJobs        []batchv1.CronJob
	Jobs            []batchv1.Job
	Services        []corev1.Service
	Ingresses       []networkingv1.Ingress
	ConfigMaps      []corev1.ConfigMap
	PVCs            []corev1.PersistentVolumeClaim
	HPAs            []autoscalingv2.HorizontalPodAutoscaler
	NetworkPolicies []networkingv1.NetworkPolicy
}
