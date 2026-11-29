// Package testutil holds helpers shared by tests.
package testutil

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/bmscomp/topo/internal/collect"
)

// LoadObjects decodes the multi-document manifest at path; kinds client-go does not know
// (custom resources) decode as *unstructured.Unstructured.
func LoadObjects(t *testing.T, path string) []runtime.Object {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var objs []runtime.Object
	rd := utilyaml.NewYAMLReader(bufio.NewReader(f))
	for {
		doc, err := rd.Read()
		if errors.Is(err, io.EOF) {
			return objs
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(doc, nil, nil)
		if runtime.IsNotRegisteredError(err) {
			u := &unstructured.Unstructured{}
			if err = yaml.Unmarshal(doc, &u.Object); err == nil {
				obj = u
			}
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		objs = append(objs, obj)
	}
}

// LoadResources decodes the multi-document manifest at path into Resources.
func LoadResources(t *testing.T, path string) collect.Resources {
	t.Helper()
	var r collect.Resources
	for _, obj := range LoadObjects(t, path) {
		switch o := obj.(type) {
		case *corev1.Node:
			r.Nodes = append(r.Nodes, *o)
		case *corev1.Namespace:
			r.Namespaces = append(r.Namespaces, *o)
		case *appsv1.Deployment:
			r.Deployments = append(r.Deployments, *o)
		case *appsv1.StatefulSet:
			r.StatefulSets = append(r.StatefulSets, *o)
		case *appsv1.DaemonSet:
			r.DaemonSets = append(r.DaemonSets, *o)
		case *batchv1.CronJob:
			r.CronJobs = append(r.CronJobs, *o)
		case *batchv1.Job:
			r.Jobs = append(r.Jobs, *o)
		case *corev1.Pod:
			if collect.OperatorOwned(*o) { // the filter Collect applies
				r.Pods = append(r.Pods, *o)
			}
		case *corev1.Service:
			r.Services = append(r.Services, *o)
		case *networkingv1.Ingress:
			r.Ingresses = append(r.Ingresses, *o)
		case *corev1.ConfigMap, *corev1.PersistentVolumeClaim:
			// not collected: their components come from pod-template references
		case *autoscalingv2.HorizontalPodAutoscaler:
			r.HPAs = append(r.HPAs, *o)
		case *networkingv1.NetworkPolicy:
			r.NetworkPolicies = append(r.NetworkPolicies, *o)
		case *unstructured.Unstructured:
			var err error
			switch o.GetKind() {
			case "HTTPRoute", "GRPCRoute":
				var rt collect.Route
				err = runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &rt)
				r.Routes = append(r.Routes, rt)
			case "Rollout":
				var ro collect.Rollout
				err = runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &ro)
				r.Rollouts = append(r.Rollouts, ro)
			default:
				t.Fatalf("%s: unsupported custom resource %s", path, o.GetKind())
			}
			if err != nil {
				t.Fatalf("%s: %s/%s: %v", path, o.GetKind(), o.GetName(), err)
			}
		default:
			t.Fatalf("%s: unsupported object %T", path, obj)
		}
	}
	return r
}

// Fakes serves objs from fake clients: custom resources from the dynamic one, the rest from the typed one.
func Fakes(objs []runtime.Object) (kubernetes.Interface, dynamic.Interface) {
	var typed, custom []runtime.Object
	for _, o := range objs {
		if _, ok := o.(*unstructured.Unstructured); ok {
			custom = append(custom, o)
		} else {
			typed = append(typed, o)
		}
	}
	return fake.NewClientset(typed...), dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), collect.ListKinds, custom...)
}
