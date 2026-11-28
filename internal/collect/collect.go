// Package collect reads the cluster resources kubectl-topo needs.
package collect

import (
	"context"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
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
	Pods            []corev1.Pod // only those OperatorOwned keeps
	Services        []corev1.Service
	Ingresses       []networkingv1.Ingress
	HPAs            []autoscalingv2.HorizontalPodAutoscaler
	NetworkPolicies []networkingv1.NetworkPolicy
}

// Collect lists every kind kubectl-topo reads, in namespace ns ("" means all).
// A forbidden kind becomes a warning; any other failure is an error.
func Collect(ctx context.Context, cs kubernetes.Interface, ns string) (Resources, []string, error) {
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		return Resources{}, nil, fmt.Errorf("server version: %w", err)
	}
	c := &collector{ctx: ctx}
	r := Resources{Version: v.GitVersion}
	r.Nodes = listAll(c, "nodes", cs.CoreV1().Nodes().List, func(l *corev1.NodeList) []corev1.Node { return l.Items })
	r.Namespaces = listAll(c, "namespaces", cs.CoreV1().Namespaces().List, func(l *corev1.NamespaceList) []corev1.Namespace { return l.Items })
	if ns != "" && r.Namespaces != nil { // nil: forbidden, so existence is unknown
		// the namespace list is cluster-wide; keep it to the namespace the apps come from
		r.Namespaces = slices.DeleteFunc(r.Namespaces, func(n corev1.Namespace) bool { return n.Name != ns })
		if len(r.Namespaces) == 0 {
			c.warnings = append(c.warnings, fmt.Sprintf("namespace %q not found", ns))
		}
	}
	r.Deployments = listAll(c, "deployments", cs.AppsV1().Deployments(ns).List, func(l *appsv1.DeploymentList) []appsv1.Deployment { return l.Items })
	r.StatefulSets = listAll(c, "statefulsets", cs.AppsV1().StatefulSets(ns).List, func(l *appsv1.StatefulSetList) []appsv1.StatefulSet { return l.Items })
	r.DaemonSets = listAll(c, "daemonsets", cs.AppsV1().DaemonSets(ns).List, func(l *appsv1.DaemonSetList) []appsv1.DaemonSet { return l.Items })
	r.CronJobs = listAll(c, "cronjobs", cs.BatchV1().CronJobs(ns).List, func(l *batchv1.CronJobList) []batchv1.CronJob { return l.Items })
	r.Jobs = listAll(c, "jobs", cs.BatchV1().Jobs(ns).List, func(l *batchv1.JobList) []batchv1.Job { return slices.DeleteFunc(l.Items, ownedByCronJob) })
	r.Pods = listAll(c, "pods", cs.CoreV1().Pods(ns).List, func(l *corev1.PodList) []corev1.Pod {
		return slices.DeleteFunc(l.Items, func(p corev1.Pod) bool { return !OperatorOwned(p) })
	})
	r.Services = listAll(c, "services", cs.CoreV1().Services(ns).List, func(l *corev1.ServiceList) []corev1.Service { return l.Items })
	r.Ingresses = listAll(c, "ingresses", cs.NetworkingV1().Ingresses(ns).List, func(l *networkingv1.IngressList) []networkingv1.Ingress { return l.Items })
	r.HPAs = listAll(c, "horizontalpodautoscalers", cs.AutoscalingV2().HorizontalPodAutoscalers(ns).List, func(l *autoscalingv2.HorizontalPodAutoscalerList) []autoscalingv2.HorizontalPodAutoscaler {
		return l.Items
	})
	r.NetworkPolicies = listAll(c, "networkpolicies", cs.NetworkingV1().NetworkPolicies(ns).List, func(l *networkingv1.NetworkPolicyList) []networkingv1.NetworkPolicy { return l.Items })
	if c.err != nil {
		return Resources{}, nil, c.err
	}
	return r, c.warnings, nil
}

type collector struct {
	ctx      context.Context
	warnings []string
	err      error
}

// listAll pages through one kind 500 items at a time; after the first hard error it lists nothing more.
func listAll[L interface{ GetContinue() string }, T any](c *collector, resource string, list func(context.Context, metav1.ListOptions) (L, error), items func(L) []T) []T {
	if c.err != nil {
		return nil
	}
	var all []T
	opts := metav1.ListOptions{Limit: 500}
	for {
		l, err := list(c.ctx, opts)
		if apierrors.IsForbidden(err) {
			c.warnings = append(c.warnings, fmt.Sprintf("skipping %s: %v", resource, err))
			return nil
		}
		if err != nil {
			c.err = fmt.Errorf("list %s: %w", resource, err)
			return nil
		}
		all = append(all, items(l)...)
		if l.GetContinue() == "" {
			return all
		}
		opts.Continue = l.GetContinue()
	}
}

// ownedByCronJob reports whether a CronJob created j: the CronJob already stands for it.
func ownedByCronJob(j batchv1.Job) bool {
	return slices.ContainsFunc(j.OwnerReferences, func(o metav1.OwnerReference) bool { return o.Kind == "CronJob" })
}

// OperatorOwned reports whether p's controller is an operator's custom resource (Strimzi's
// StrimziPodSet, CloudNativePG's Cluster): the built-in owners already stand for their pods,
// and a mirror pod's Node is not a workload.
// Finished pods (Succeeded, Failed) are skipped: run-style operators keep them, and evicted pods would inflate replicas.
// shortcut: bare pods (no controller) are skipped, list them too if one-off pods matter.
// shortcut: a pod behind a ReplicaSet a CRD owns (Argo Rollouts) is skipped with it, follow the ReplicaSet's owner if Rollouts matter.
// shortcut: running per-run pods (Argo Workflow, Tekton TaskRun) still show; compare.ignoreKinds hides them, filter by owner kind if they get noisy.
func OperatorOwned(p corev1.Pod) bool {
	o := metav1.GetControllerOf(&p)
	return o != nil && !slices.Contains([]string{"ReplicaSet", "StatefulSet", "DaemonSet", "Job", "Node"}, o.Kind) &&
		p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed
}
