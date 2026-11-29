// Package collect reads the cluster resources kubectl-topo needs.
package collect

import (
	"context"
	"fmt"
	"slices"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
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
	Routes          []Route   // Gateway API HTTPRoutes and GRPCRoutes
	Rollouts        []Rollout // Argo Rollouts
}

// Route is a Gateway API HTTPRoute or GRPCRoute, reduced to the backends it sends traffic to.
type Route struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              struct {
		Rules []struct {
			BackendRefs []BackendRef `json:"backendRefs"`
		} `json:"rules"`
	} `json:"spec"`
}

// BackendRef is one backend of a route rule; empty Group and Kind mean a Service.
type BackendRef struct {
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// Rollout is an Argo Rollout, reduced to its replicas and pod template.
// shortcut: a Rollout using spec.workloadRef has an empty template here (no images, no selects),
// read the Deployment it references if that matters.
type Rollout struct {
	metav1.ObjectMeta `json:"metadata"`
	Spec              struct {
		Replicas *int32                 `json:"replicas"`
		Template corev1.PodTemplateSpec `json:"template"`
	} `json:"spec"`
}

// The custom resources Collect reads; a cluster without their CRD answers 404 and they are skipped.
// shortcut: only Gateway API v1 is read, clusters still on v1beta1 routes (before Gateway API 1.0) show none.
var (
	httpRoutes = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
	grpcRoutes = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}
	rollouts   = schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "rollouts"}
)

// ListKinds maps those custom resources to their list kinds, as a fake dynamic client needs.
var ListKinds = map[schema.GroupVersionResource]string{httpRoutes: "HTTPRouteList", grpcRoutes: "GRPCRouteList", rollouts: "RolloutList"}

// fromUnstructured converts the items of l to T.
// shortcut: an item that does not convert (a field of the wrong type) is skipped silently; the API server validates CRD schemas.
func fromUnstructured[T any](l *unstructured.UnstructuredList) []T {
	var out []T
	for _, u := range l.Items {
		var t T
		if runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &t) == nil {
			out = append(out, t)
		}
	}
	return out
}

// Collect lists every kind kubectl-topo reads, in namespace ns ("" means all), all kinds at once;
// the custom resources only with dyn, which may be nil. A forbidden kind becomes a warning, a kind
// the API does not serve (its CRD is not installed) is skipped, any other failure is an error.
func Collect(ctx context.Context, cs kubernetes.Interface, dyn dynamic.Interface, ns string) (Resources, []string, error) {
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		return Resources{}, nil, fmt.Errorf("server version: %w", err)
	}
	g, gctx := errgroup.WithContext(ctx)
	c := &collector{ctx: gctx, g: g}
	r := Resources{Version: v.GitVersion}
	listAll(c, &r.Nodes, "nodes", cs.CoreV1().Nodes().List, func(l *corev1.NodeList) []corev1.Node { return l.Items })
	listAll(c, &r.Namespaces, "namespaces", cs.CoreV1().Namespaces().List, func(l *corev1.NamespaceList) []corev1.Namespace { return l.Items })
	nsWarning := c.slot() // filled after the lists, kept in place so warnings stay in kind order
	listAll(c, &r.Deployments, "deployments", cs.AppsV1().Deployments(ns).List, func(l *appsv1.DeploymentList) []appsv1.Deployment { return l.Items })
	listAll(c, &r.StatefulSets, "statefulsets", cs.AppsV1().StatefulSets(ns).List, func(l *appsv1.StatefulSetList) []appsv1.StatefulSet { return l.Items })
	listAll(c, &r.DaemonSets, "daemonsets", cs.AppsV1().DaemonSets(ns).List, func(l *appsv1.DaemonSetList) []appsv1.DaemonSet { return l.Items })
	listAll(c, &r.CronJobs, "cronjobs", cs.BatchV1().CronJobs(ns).List, func(l *batchv1.CronJobList) []batchv1.CronJob { return l.Items })
	listAll(c, &r.Jobs, "jobs", cs.BatchV1().Jobs(ns).List, func(l *batchv1.JobList) []batchv1.Job { return slices.DeleteFunc(l.Items, ownedByCronJob) })
	listAll(c, &r.Pods, "pods", cs.CoreV1().Pods(ns).List, func(l *corev1.PodList) []corev1.Pod {
		return slices.DeleteFunc(l.Items, func(p corev1.Pod) bool { return !OperatorOwned(p) })
	})
	listAll(c, &r.Services, "services", cs.CoreV1().Services(ns).List, func(l *corev1.ServiceList) []corev1.Service { return l.Items })
	listAll(c, &r.Ingresses, "ingresses", cs.NetworkingV1().Ingresses(ns).List, func(l *networkingv1.IngressList) []networkingv1.Ingress { return l.Items })
	listAll(c, &r.HPAs, "horizontalpodautoscalers", cs.AutoscalingV2().HorizontalPodAutoscalers(ns).List, func(l *autoscalingv2.HorizontalPodAutoscalerList) []autoscalingv2.HorizontalPodAutoscaler {
		return l.Items
	})
	listAll(c, &r.NetworkPolicies, "networkpolicies", cs.NetworkingV1().NetworkPolicies(ns).List, func(l *networkingv1.NetworkPolicyList) []networkingv1.NetworkPolicy { return l.Items })
	var grpc []Route // its own slice: the httproutes goroutine appends to r.Routes
	if dyn != nil {
		listAll(c, &r.Routes, "httproutes", dyn.Resource(httpRoutes).Namespace(ns).List, fromUnstructured[Route])
		listAll(c, &grpc, "grpcroutes", dyn.Resource(grpcRoutes).Namespace(ns).List, fromUnstructured[Route])
		listAll(c, &r.Rollouts, "rollouts", dyn.Resource(rollouts).Namespace(ns).List, fromUnstructured[Rollout])
	}
	if err := c.g.Wait(); err != nil {
		return Resources{}, nil, err
	}
	r.Routes = append(r.Routes, grpc...)
	if ns != "" && r.Namespaces != nil { // nil: forbidden, so existence is unknown
		// the namespace list is cluster-wide; keep it to the namespace the apps come from
		r.Namespaces = slices.DeleteFunc(r.Namespaces, func(n corev1.Namespace) bool { return n.Name != ns })
		if len(r.Namespaces) == 0 {
			*nsWarning = fmt.Sprintf("namespace %q not found", ns)
		}
	}
	var warnings []string
	for _, w := range c.warnings {
		if *w != "" {
			warnings = append(warnings, *w)
		}
	}
	return r, warnings, nil
}

type collector struct {
	ctx      context.Context // canceled on the first hard error, so the other lists stop
	g        *errgroup.Group
	warnings []*string // one per kind, in call order, so warnings come out the same whichever list answers first
}

func (c *collector) slot() *string {
	w := new(string)
	c.warnings = append(c.warnings, w)
	return w
}

// listAll lists one kind into dst in its own goroutine, 500 items at a time.
// Forbidden leaves dst nil with a warning; any other error fails Collect.
func listAll[L interface{ GetContinue() string }, T any](c *collector, dst *[]T, resource string, list func(context.Context, metav1.ListOptions) (L, error), items func(L) []T) {
	warning := c.slot()
	c.g.Go(func() error {
		opts := metav1.ListOptions{Limit: 500}
		for {
			l, err := list(c.ctx, opts)
			if apierrors.IsNotFound(err) { // the API does not serve the kind: a CRD that is not installed
				*dst = nil
				return nil
			}
			if apierrors.IsForbidden(err) {
				*dst, *warning = nil, fmt.Sprintf("skipping %s: %v", resource, err)
				return nil
			}
			if err != nil {
				return fmt.Errorf("list %s: %w", resource, err)
			}
			*dst = append(*dst, items(l)...)
			if l.GetContinue() == "" {
				return nil
			}
			opts.Continue = l.GetContinue()
		}
	})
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
