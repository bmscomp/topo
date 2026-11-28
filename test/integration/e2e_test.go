//go:build integration

// Package integration runs the kubectl-topo binary against a real kind cluster (make integration).
// It needs docker, kind and kubectl on PATH. Every command gets KUBECONFIG set to the cluster's
// own temp file, so the user's kubeconfig is never read. TOPO_IT_KEEP=1 keeps the cluster.
package integration

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bmscomp/kubectl-topo/internal/compare"
	"github.com/bmscomp/kubectl-topo/internal/model"
)

const (
	clusterName = "topo-it"
	kubeContext = "kind-" + clusterName
)

func TestE2E(t *testing.T) {
	for _, tool := range []string{"docker", "kind", "kubectl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("skipping: %s is not on PATH", tool)
		}
	}
	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "kubeconfig")
	// an empty XDG_CONFIG_HOME keeps the user's kubectl-topo config out too; the last KUBECONFIG wins
	env := append(os.Environ(), "KUBECONFIG="+kubeconfig, "XDG_CONFIG_HOME="+t.TempDir())

	// run runs name args with env and returns its exit code, stdout and stderr.
	run := func(t *testing.T, stdin, name string, args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env, cmd.Stdin = env, strings.NewReader(stdin)
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil && !errors.As(err, new(*exec.ExitError)) {
			t.Fatalf("%s: %v", name, err)
		}
		return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
	}
	must := func(t *testing.T, stdin, name string, args ...string) string {
		t.Helper()
		code, out, errOut := run(t, stdin, name, args...)
		if code != 0 {
			t.Fatalf("%s %s: exit %d\n%s", name, strings.Join(args, " "), code, errOut)
		}
		return out
	}
	decode := func(t *testing.T, s string, v any) {
		t.Helper()
		if err := json.Unmarshal([]byte(s), v); err != nil {
			t.Fatalf("decode %T: %v\n%s", v, err, s)
		}
	}

	bin := filepath.Join(dir, "kubectl-topo")
	must(t, "", "go", "build", "-o", bin, "../../cmd/kubectl-topo")
	topo := func(t *testing.T, args ...string) (int, string, string) { t.Helper(); return run(t, "", bin, args...) }

	// a run killed before its cleanup (-timeout, ^C) or kept with TOPO_IT_KEEP leaves topo-it behind: start fresh
	must(t, "", "kind", "delete", "cluster", "--name", clusterName, "--kubeconfig", kubeconfig)
	t.Cleanup(func() {
		if os.Getenv("TOPO_IT_KEEP") == "1" {
			t.Logf("kept cluster %s: kind export kubeconfig --name %[1]s --kubeconfig FILE, then kind delete cluster --name %[1]s", clusterName)
			return
		}
		if code, _, errOut := run(t, "", "kind", "delete", "cluster", "--name", clusterName, "--kubeconfig", kubeconfig); code != 0 {
			t.Errorf("delete cluster %s: %s", clusterName, errOut)
		}
	})
	must(t, "", "kind", "create", "cluster", "--name", clusterName, "--kubeconfig", kubeconfig)
	must(t, "", "kubectl", "apply", "-f", "../../testdata/shop.yaml")
	snap := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(snap, []byte(must(t, "", bin, "snapshot")), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("cluster lists the shop namespace", func(t *testing.T) {
		var s model.Snapshot
		decode(t, must(t, "", bin, "cluster", "-o", "json"), &s)
		if !slices.Contains(s.Cluster.Namespaces, "shop") {
			t.Errorf("namespaces = %v, want shop among them", s.Cluster.Namespaces)
		}
	})

	t.Run("apps -A lists shop as event-driven", func(t *testing.T) {
		var apps []model.App
		decode(t, must(t, "", bin, "apps", "-A", "-o", "json"), &apps)
		i := slices.IndexFunc(apps, func(a model.App) bool { return a.Namespace == "shop" && a.Name == "shop" })
		if i < 0 || apps[i].Pattern != "event-driven" {
			t.Errorf("apps = %+v, want shop/shop with pattern event-driven", apps)
		}
	})

	t.Run("app shop has its components and inferred calls", func(t *testing.T) {
		var app model.App
		decode(t, must(t, "", bin, "app", "shop", "-n", "shop", "-o", "json"), &app)
		var keys, calls []string
		for _, c := range app.Components {
			keys = append(keys, c.Key())
		}
		for _, e := range app.Edges {
			if e.Type == model.EdgeCalls && e.Inferred {
				calls = append(calls, e.From+"→"+e.To)
			}
		}
		slices.Sort(keys)
		slices.Sort(calls)
		wantKeys := []string{
			"ConfigMap/shop/api-config", "CronJob/shop/report",
			"Deployment/shop/api", "Deployment/shop/frontend", "Deployment/shop/redis", "Deployment/shop/worker",
			"HorizontalPodAutoscaler/shop/api", "Ingress/shop/web", "PersistentVolumeClaim/shop/data", "Secret/shop/api-db",
			"Service/shop/api", "Service/shop/frontend", "Service/shop/payments", "Service/shop/postgres",
			"Service/shop/rabbitmq", "Service/shop/redis", "StatefulSet/shop/postgres", "StatefulSet/shop/rabbitmq",
		}
		wantCalls := []string{
			"Deployment/shop/api→Service/shop/payments", "Deployment/shop/api→Service/shop/postgres",
			"Deployment/shop/api→Service/shop/redis", "Deployment/shop/worker→Service/shop/rabbitmq",
		}
		if !slices.Equal(keys, wantKeys) {
			t.Errorf("components =\n%s\nwant\n%s", strings.Join(keys, "\n"), strings.Join(wantKeys, "\n"))
		}
		if !slices.Equal(calls, wantCalls) {
			t.Errorf("inferred calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(wantCalls, "\n"))
		}
	})

	t.Run("compare snapshot with live is iso", func(t *testing.T) {
		if code, out, errOut := topo(t, "compare", snap, kubeContext); code != 0 {
			t.Errorf("exit %d, want 0\n%s%s", code, out, errOut)
		}
	})

	t.Run("app nope exits 2", func(t *testing.T) {
		if code, _, errOut := topo(t, "app", "nope"); code != 2 {
			t.Errorf("exit %d, want 2; stderr: %s", code, errOut)
		}
	})

	t.Run("README ClusterRole is enough for apps -A", func(t *testing.T) {
		readme, err := os.ReadFile("../../README.md")
		if err != nil {
			t.Fatal(err)
		}
		_, rbac, _ := strings.Cut(string(readme), "## RBAC")
		_, role, _ := strings.Cut(rbac, "```yaml\n")
		role, _, _ = strings.Cut(role, "```")
		must(t, role, "kubectl", "apply", "-f", "-")
		must(t, "", "kubectl", "create", "serviceaccount", "-n", "shop", "topo-reader")
		must(t, "", "kubectl", "create", "clusterrolebinding", "topo-reader", "--clusterrole=kubectl-topo-reader", "--serviceaccount=shop:topo-reader")
		// a user with no binding first: proves --as is honored, and gives the new binding time to reach the authorizer
		if code, _, errOut := topo(t, "apps", "-A", "--as", "system:serviceaccount:shop:nobody"); code != 0 || !strings.Contains(errOut, "Warning: skipping") {
			t.Errorf("unbound user: exit %d, stderr %q; want 0 and skipping warnings", code, errOut)
		}
		if code, _, errOut := topo(t, "apps", "-A", "--as", "system:serviceaccount:shop:topo-reader"); code != 0 || errOut != "" {
			t.Errorf("exit %d, stderr %q; want 0 and no warnings", code, errOut)
		}
	})

	t.Run("compare after an image change is not iso", func(t *testing.T) {
		must(t, "", "kubectl", "set", "image", "-n", "shop", "deployment/redis", "redis=redis:6")
		code, out, errOut := topo(t, "compare", snap, kubeContext, "-o", "json")
		var r compare.Report
		decode(t, out, &r)
		want := compare.Gap{Scope: "image", Path: "shop/shop/Deployment/redis", Kind: compare.Changed, A: "docker.io/library/redis:7", B: "docker.io/library/redis:6"}
		if code != 1 || !slices.Contains(r.Gaps, want) {
			t.Errorf("exit %d, gaps %+v; want 1 and %+v\n%s", code, r.Gaps, want, errOut)
		}
	})

	t.Run("compare --ignore-tags is iso", func(t *testing.T) {
		if code, out, errOut := topo(t, "compare", "--ignore-tags", snap, kubeContext); code != 0 {
			t.Errorf("exit %d, want 0\n%s%s", code, out, errOut)
		}
	})
}
