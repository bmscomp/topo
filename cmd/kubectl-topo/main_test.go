package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/bmscomp/topo/internal/testutil"
)

const (
	shopYAML      = "../../testdata/shop.yaml"
	unlabeledYAML = "../../testdata/unlabeled.yaml"
)

// runMain runs kubectl-topo args with clients from newClient and returns the exit code, stdout and stderr.
func runMain(t *testing.T, newClient func(string) (kubernetes.Interface, error), args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // keeps the user's own config out of the tests
	t.Setenv("KUBECONFIG", os.DevNull)       // and the user's kubeconfig
	streams, _, out, errOut := genericiooptions.NewTestIOStreams()
	code := run(args, streams, newClient)
	return code, out.String(), errOut.String()
}

// snapshotFile writes the snapshot of a cluster holding the manifests to a temp file.
func snapshotFile(t *testing.T, manifests ...string) string {
	t.Helper()
	var objs []runtime.Object
	for _, p := range manifests {
		objs = append(objs, testutil.LoadObjects(t, p)...)
	}
	code, out, errOut := runMain(t, func(string) (kubernetes.Interface, error) { return fake.NewClientset(objs...), nil }, "snapshot")
	if code != 0 {
		t.Fatalf("snapshot: exit %d: %s", code, errOut)
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExitCodes(t *testing.T) {
	shop := snapshotFile(t, shopYAML)
	both := snapshotFile(t, shopYAML, unlabeledYAML) // has the misc app shop lacks
	b, err := os.ReadFile(shop)
	if err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(t.TempDir(), "edited.json") // a replica count changed by hand
	if err := os.WriteFile(edited, bytes.Replace(b, []byte(`"replicas": 3`), []byte(`"replicas": 4`), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	latest := filepath.Join(t.TempDir(), "latest.json") // no watermark: it still loads
	if err := os.WriteFile(latest, bytes.Replace(bytes.TrimRight(b, " \t\n"), []byte("nginx:1.27"), []byte("nginx:latest"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	noClient := func(name string) (kubernetes.Interface, error) {
		t.Errorf("newClient(%q) called", name)
		return nil, errors.New("no cluster")
	}
	for _, tc := range []struct {
		name      string
		newClient func(string) (kubernetes.Interface, error)
		args      []string
		code      int
	}{
		{"iso", noClient, []string{"compare", shop, shop}, 0},
		{"not iso", noClient, []string{"compare", shop, both}, 1},
		{"nonexistent context", nil, []string{"compare", shop, "nope"}, 2},
		{"bad flag", nil, []string{"apps", "--bogus"}, 2},
		{"verify unchanged", noClient, []string{"verify", shop, both}, 0},
		{"verify edited", noClient, []string{"verify", shop, edited}, 1},
		{"verify missing file", noClient, []string{"verify", "nope.json"}, 2},
		{"compare edited snapshot", noClient, []string{"compare", edited, shop}, 2},
		{"check clean", noClient, []string{"check", shop}, 0},
		{"check finding", noClient, []string{"check", latest}, 1},
		{"check live", nil, []string{"check"}, 2}, // no kubeconfig in the test: an error, not a finding
		{"check mermaid", noClient, []string{"check", shop, "-o", "mermaid"}, 2},
	} {
		code, _, errOut := runMain(t, tc.newClient, tc.args...)
		if code != tc.code {
			t.Errorf("%s: exit %d, want %d; stderr: %s", tc.name, code, tc.code, errOut)
		}
		if got := strings.HasPrefix(errOut, "Error: "); got != (tc.code == 2) {
			t.Errorf("%s: stderr %q, want an Error: line only on exit 2", tc.name, errOut)
		}
	}
}

func TestForbiddenKindWarnsAndExitsZero(t *testing.T) {
	cs := fake.NewClientset(testutil.LoadObjects(t, shopYAML)...)
	cs.PrependReactor("list", "ingresses", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, "", errors.New("rbac"))
	})
	code, out, errOut := runMain(t, func(string) (kubernetes.Interface, error) { return cs, nil }, "apps")
	if code != 0 {
		t.Errorf("exit %d, want 0; stderr: %s", code, errOut)
	}
	if !strings.Contains(out, "shop") {
		t.Errorf("stdout lacks the shop app:\n%s", out)
	}
	if !strings.HasPrefix(errOut, "Warning: ") || !strings.Contains(errOut, "ingresses") {
		t.Errorf("stderr = %q, want a Warning: about ingresses", errOut)
	}
}
