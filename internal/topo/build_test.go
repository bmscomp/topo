package topo

import (
	"cmp"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/kubectl-topo/internal/collect"
	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/testutil"
)

func TestBuildSorted(t *testing.T) {
	r := testutil.LoadResources(t, "../../testdata/shop.yaml")
	r.Deployments = append(r.Deployments, testutil.LoadResources(t, "../../testdata/unlabeled.yaml").Deployments...)
	r.Version = "v1.31.0"
	s := Build(r, config.Default())
	var got []string
	for _, a := range s.Apps {
		got = append(got, a.Namespace+"/"+a.Name)
		if !slices.IsSortedFunc(a.Components, func(x, y model.Component) int { return cmp.Compare(x.Key(), y.Key()) }) {
			t.Errorf("%s components not sorted by Key", a.Name)
		}
	}
	if want := []string{"misc/ns:misc", "shop/shop"}; !slices.Equal(got, want) {
		t.Errorf("apps = %v, want %v", got, want)
	}
	if s.Cluster.Version != "v1.31.0" {
		t.Errorf("version = %q", s.Cluster.Version)
	}
}

func TestBuildNodes(t *testing.T) {
	n := corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cp", Labels: map[string]string{
			"node-role.kubernetes.io/control-plane": "",
			"kubernetes.io/arch":                    "arm64",
			"kubernetes.io/os":                      "linux",
		}},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.31.0"},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	r := collect.Resources{Nodes: []corev1.Node{n}, Namespaces: []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "default"}}}}
	s := Build(r, config.Default())
	want := model.Node{Name: "cp", Role: "control-plane", Arch: "arm64", OS: "linux", KubeletVersion: "v1.31.0", Ready: true}
	if !slices.Equal(s.Cluster.Nodes, []model.Node{want}) {
		t.Errorf("nodes = %+v, want [%+v]", s.Cluster.Nodes, want)
	}
	if !slices.Equal(s.Cluster.Namespaces, []string{"default"}) {
		t.Errorf("namespaces = %v", s.Cluster.Namespaces)
	}
}
