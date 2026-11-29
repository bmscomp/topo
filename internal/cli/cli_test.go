package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/testutil"
	"github.com/bmscomp/topo/internal/topo"
)

const (
	shopYAML      = "../../testdata/shop.yaml"
	unlabeledYAML = "../../testdata/unlabeled.yaml"
)

// run executes kubectl-topo args with clients from newClient and returns its stdout.
func run(t *testing.T, newClient func(string) (kubernetes.Interface, error), args ...string) (string, error) {
	t.Helper()
	streams, _, out, _ := genericiooptions.NewTestIOStreams()
	cmd := NewRoot(streams, newClient, nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // keeps the user's own config out of the tests
	t.Setenv("KUBECONFIG", os.DevNull)       // and the user's kubeconfig
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// fakeFrom serves the fixture manifests to every kube context.
func fakeFrom(t *testing.T, paths ...string) func(string) (kubernetes.Interface, error) {
	var objs []runtime.Object
	for _, p := range paths {
		objs = append(objs, testutil.LoadObjects(t, p)...)
	}
	return func(string) (kubernetes.Interface, error) { return fake.NewClientset(objs...), nil }
}

// writeSnapshot builds r into a Snapshot and writes it to a temp JSON file.
func writeSnapshot(t *testing.T, r collect.Resources) string {
	b, err := json.Marshal(topo.Build(r, config.Default()))
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "snapshot.json", string(b))
}

// writeFile writes body to a temp file named name and returns its path.
func writeFile(t *testing.T, name, body string) string {
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func noClient(t *testing.T) func(string) (kubernetes.Interface, error) {
	return func(name string) (kubernetes.Interface, error) {
		t.Errorf("newClient(%q) called", name)
		return nil, errors.New("no cluster")
	}
}

func TestAppsCommandTable(t *testing.T) {
	out, err := run(t, fakeFrom(t, shopYAML), "apps")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"shop", "event-driven"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestExplicitMissingConfigIsError(t *testing.T) {
	_, err := run(t, noClient(t), "--config", "/nonexistent.yaml", "apps")
	if err == nil || !strings.Contains(err.Error(), "/nonexistent.yaml") {
		t.Errorf("err = %v, want error mentioning /nonexistent.yaml", err)
	}
}

func TestAppNotFound(t *testing.T) {
	_, err := run(t, fakeFrom(t, shopYAML, unlabeledYAML), "app", "nope")
	want := `app "nope" not found; available: ns:misc, shop`
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
}

func TestExplicitNamespaceIsNotExcluded(t *testing.T) {
	out, err := run(t, fakeFrom(t, unlabeledYAML), "apps", "-n", "kube-system")
	if err != nil || !strings.Contains(out, "ns:kube-system") {
		t.Errorf("apps -n kube-system: err = %v, output lacks ns:kube-system:\n%s", err, out)
	}
}

func TestAppNotFoundNoApps(t *testing.T) {
	_, err := run(t, fakeFrom(t, shopYAML), "app", "nope", "-n", "empty")
	if want := `app "nope" not found; there are no apps`; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
}

func TestClusterNamespaceShowsOnlyThatNamespace(t *testing.T) {
	out, err := run(t, fakeFrom(t, shopYAML, unlabeledYAML), "cluster", "-n", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "shop ") || strings.Contains(out, "misc") || strings.Contains(out, "kube-system") {
		t.Errorf("cluster -n shop lists other namespaces, whose app counts it does not know:\n%s", out)
	}
}

func TestSnapshotNoWarningsIsEmptyList(t *testing.T) {
	out, err := run(t, fakeFrom(t, shopYAML), "snapshot")
	if err != nil || !strings.Contains(out, `"warnings": []`) {
		t.Errorf("err = %v, output lacks \"warnings\": []:\n%s", err, out)
	}
}

func TestCompareSnapshotFiles(t *testing.T) {
	a := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	r := testutil.LoadResources(t, shopYAML)
	for i := range r.Deployments {
		if r.Deployments[i].Name == "redis" {
			r.Deployments[i].Spec.Template.Spec.Containers[0].Image = "redis:6"
		}
	}
	b := writeSnapshot(t, r)

	out, err := run(t, noClient(t), "compare", a, b)
	if !errors.Is(err, ErrNotIso) {
		t.Fatalf("err = %v, want ErrNotIso", err)
	}
	if !strings.Contains(out, "image") {
		t.Errorf("output lacks the image gap:\n%s", out)
	}

	if _, err := run(t, noClient(t), "compare", a, b, "--ignore-tags"); err != nil {
		t.Errorf("--ignore-tags: err = %v, want iso", err)
	}
}

// writeShop writes the shop Snapshot, its one app changed by edit, to a temp JSON file.
func writeShop(t *testing.T, edit func(*model.App)) string {
	s := topo.Build(testutil.LoadResources(t, shopYAML), config.Default())
	edit(&s.Apps[0])
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "snapshot.json", string(b))
}

// worker returns the worker component of the shop app.
func worker(app *model.App) *model.Component {
	return &app.Components[slices.IndexFunc(app.Components, func(c model.Component) bool { return c.Name == "worker" })]
}

func newWorkerTag(app *model.App) { worker(app).Images = []string{"ghcr.io/acme/worker:2.2"} }

func TestCompareFlagsMakeIso(t *testing.T) {
	a := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	for flag, edit := range map[string]func(*model.App){
		"--ignore-tags":     newWorkerTag,
		"--ignore-replicas": func(app *model.App) { worker(app).Replicas = 4 },
		"--match-by-name":   func(app *model.App) { app.Namespace = "shop-staging" },
	} {
		b := writeShop(t, edit)
		if _, err := run(t, noClient(t), "compare", a, b); !errors.Is(err, ErrNotIso) {
			t.Errorf("%s: without the flag err = %v, want ErrNotIso", flag, err)
		}
		if out, err := run(t, noClient(t), "compare", a, b, flag); err != nil {
			t.Errorf("%s: err = %v, want iso\n%s", flag, err, out)
		}
	}
}

func TestCompareFlagOverridesConfig(t *testing.T) {
	a := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	b := writeShop(t, newWorkerTag)
	cfg := writeFile(t, "config.yaml", "compare:\n  ignoreTags: true\n")
	if _, err := run(t, noClient(t), "--config", cfg, "compare", a, b); err != nil {
		t.Errorf("config ignoreTags: err = %v, want iso", err)
	}
	if _, err := run(t, noClient(t), "--config", cfg, "compare", a, b, "--ignore-tags=false"); !errors.Is(err, ErrNotIso) {
		t.Errorf("--ignore-tags=false over config ignoreTags: err = %v, want ErrNotIso", err)
	}
}

func TestCompareFileAndContext(t *testing.T) {
	a := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	var contexts []string
	shop := fakeFrom(t, shopYAML)
	newClient := func(name string) (kubernetes.Interface, error) {
		contexts = append(contexts, name)
		return shop(name)
	}
	out, err := run(t, newClient, "compare", a, "kind-b")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !slices.Equal(contexts, []string{"kind-b"}) {
		t.Errorf("contexts = %v, want [kind-b]", contexts)
	}
	if !strings.Contains(out, "ISO: yes") {
		t.Errorf("output lacks ISO: yes:\n%s", out)
	}
}

func TestCompareMistypedPath(t *testing.T) {
	snap := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	_, err := run(t, noClient(t), "compare", "./nope.json", snap)
	if err == nil || !strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "context") {
		t.Errorf("err = %v, want a file does not exist error", err)
	}

	// EKS names its contexts arn:...:cluster/NAME: a kube context named like a path is still a context
	eks := "arn:aws:eks:eu-west-1:1:cluster/prod"
	ocp := "default/api-x:6443/kube:admin" // OpenShift's NAMESPACE/HOST:PORT/USER
	kubeconfig := writeFile(t, "kubeconfig", "apiVersion: v1\nkind: Config\ncontexts:\n- name: "+eks+"\n  context: {}\n- name: "+ocp+"\n  context: {}\n")
	var contexts []string
	shop := fakeFrom(t, shopYAML)
	newClient := func(name string) (kubernetes.Interface, error) {
		contexts = append(contexts, name)
		return shop(name)
	}
	if out, err := run(t, newClient, "--kubeconfig", kubeconfig, "compare", snap, eks); err != nil || !slices.Equal(contexts, []string{eks}) {
		t.Errorf("err = %v, contexts = %v, want iso against context %s\n%s", err, contexts, eks, out)
	}

	// any stat error, not only not-exist, falls back to a context: here ./default is a file, so stat fails with ENOTDIR
	t.Chdir(filepath.Dir(writeFile(t, "default", "")))
	contexts = nil
	if out, err := run(t, newClient, "--kubeconfig", kubeconfig, "compare", snap, ocp); err != nil || !slices.Equal(contexts, []string{ocp}) {
		t.Errorf("err = %v, contexts = %v, want iso against context %s\n%s", err, contexts, ocp, out)
	}
}

func TestCompareNamespaceFiltersSnapshotFile(t *testing.T) {
	both, err := run(t, fakeFrom(t, shopYAML, unlabeledYAML), "snapshot")
	if err != nil {
		t.Fatal(err)
	}
	a := writeFile(t, "a.json", both)
	b := writeSnapshot(t, testutil.LoadResources(t, shopYAML)) // lacks the misc app
	if _, err := run(t, noClient(t), "compare", a, b); !errors.Is(err, ErrNotIso) {
		t.Fatalf("err = %v, want ErrNotIso", err)
	}
	if out, err := run(t, noClient(t), "compare", "-n", "shop", a, b); err != nil {
		t.Errorf("-n shop: err = %v, want iso\n%s", err, out)
	}
}

func TestSnapshotCurrentContextName(t *testing.T) {
	kubeconfig := writeFile(t, "kubeconfig", "apiVersion: v1\nkind: Config\ncurrent-context: ctx-x\n")
	out, err := run(t, fakeFrom(t, shopYAML), "--kubeconfig", kubeconfig, "snapshot")
	if err != nil {
		t.Fatal(err)
	}
	var s model.Snapshot
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	if s.Cluster.Context != "ctx-x" {
		t.Errorf("cluster.context = %q, want ctx-x", s.Cluster.Context)
	}
}

func TestCompareRejectsNonSnapshotJSON(t *testing.T) {
	snap := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	app, err := run(t, fakeFrom(t, shopYAML), "app", "shop", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"app": app, "report": `{"iso":true,"gaps":[],"summary":{}}`, "empty": `{}`} {
		path := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, noClient(t), "compare", path, snap); err == nil || errors.Is(err, ErrNotIso) {
			t.Errorf("%s: err = %v, want a load error", name, err)
		}
	}
}

func TestCompareSnapshotSchemaVersions(t *testing.T) {
	snap := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	b, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"schemaVersion":1`) {
		t.Fatalf("snapshot lacks schemaVersion 1: %s", b)
	}
	// a field this version does not know: refused at its own schema version, ignored from a newer one
	extra := strings.Replace(string(b), `"schemaVersion":1`, `"schemaVersion":1,"owners":[]`, 1)
	newer := strings.Replace(extra, `"schemaVersion":1`, `"schemaVersion":99`, 1)

	streams, _, out, errOut := genericiooptions.NewTestIOStreams()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cmd := NewRoot(streams, noClient(t), nil)
	cmd.SetArgs([]string{"compare", writeFile(t, "newer.json", newer), snap})
	if err := cmd.Execute(); err != nil {
		t.Errorf("newer schema: err = %v, want iso\n%s", err, out)
	}
	if !strings.Contains(errOut.String(), "newer kubectl-topo") {
		t.Errorf("newer schema: stderr lacks the warning: %q", errOut)
	}
	if _, err := run(t, noClient(t), "compare", writeFile(t, "extra.json", extra), snap); err == nil || !strings.Contains(err.Error(), "not a snapshot file") {
		t.Errorf("unknown field at schema 1: err = %v, want not a snapshot file", err)
	}
	// snapshots from before schemaVersion (v0.3 and older) still load
	old := strings.Replace(string(b), `"schemaVersion":1,`, ``, 1)
	if _, err := run(t, noClient(t), "compare", writeFile(t, "old.json", old), snap); err != nil {
		t.Errorf("no schemaVersion: err = %v, want iso", err)
	}
}

func TestVersionFlag(t *testing.T) {
	streams, _, out, _ := genericiooptions.NewTestIOStreams()
	cmd := NewRoot(streams, noClient(t), nil)
	cmd.Version = "1.2.3"
	cmd.SetArgs([]string{"--version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1.2.3") {
		t.Errorf("--version printed %q", out.String())
	}
}

// -v is kubectl's verbosity habit, so it must not mean --version.
func TestNoVersionShorthand(t *testing.T) {
	streams, _, _, _ := genericiooptions.NewTestIOStreams()
	cmd := NewRoot(streams, noClient(t), nil)
	cmd.Version = "1.2.3"
	cmd.SetArgs([]string{"-v"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown shorthand flag") {
		t.Errorf("-v: got error %v, want unknown shorthand flag", err)
	}
}

func TestCheck(t *testing.T) {
	out, err := run(t, fakeFrom(t, shopYAML), "check")
	if err != nil || !strings.Contains(out, "No findings.") {
		t.Errorf("clean shop: err = %v, out = %q", err, out)
	}
	if out, err := run(t, fakeFrom(t, shopYAML), "check", "-o", "json"); err != nil || !strings.HasPrefix(out, "[]") {
		t.Errorf("clean shop -o json: err = %v, out = %q, want []", err, out)
	}
	objs := testutil.LoadObjects(t, shopYAML)
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok && d.Name == "worker" {
			d.Spec.Template.Spec.Containers[0].Image = "ghcr.io/acme/worker"
		}
	}
	out, err = run(t, func(string) (kubernetes.Interface, error) { return fake.NewClientset(objs...), nil }, "check")
	if !errors.Is(err, ErrFindings) || !strings.Contains(out, "image-latest   shop/shop   Deployment/worker   ghcr.io/acme/worker:latest") {
		t.Errorf("untagged worker: err = %v, out:\n%s", err, out)
	}
}

func TestCompareWarnsOnSchemaMismatch(t *testing.T) {
	snap := writeSnapshot(t, testutil.LoadResources(t, shopYAML))
	b, err := os.ReadFile(snap)
	if err != nil {
		t.Fatal(err)
	}
	old := writeFile(t, "old.json", strings.Replace(string(b), `"schemaVersion":1,`, ``, 1))
	for args, warn := range map[[2]string]bool{{old, snap}: true, {snap, snap}: false} {
		streams, _, _, errOut := genericiooptions.NewTestIOStreams()
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		cmd := NewRoot(streams, noClient(t), nil)
		cmd.SetArgs([]string{"compare", args[0], args[1]})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(errOut.String(), "different kubectl-topo versions"); got != warn {
			t.Errorf("compare %v: warned = %v, want %v; stderr: %q", args, got, warn, errOut)
		}
	}
}

// custom resources come from the dynamic client: the Rollout shows, and its route's missing backend is a finding
func TestCustomResourcesFromDynamicClient(t *testing.T) {
	kube, dyn := testutil.Fakes(testutil.LoadObjects(t, "../../testdata/crds.yaml"))
	streams, _, out, errOut := genericiooptions.NewTestIOStreams()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cmd := NewRoot(streams,
		func(string) (kubernetes.Interface, error) { return kube, nil },
		func(string) (dynamic.Interface, error) { return dyn, nil })
	cmd.SetArgs([]string{"check"})
	if err := cmd.Execute(); !errors.Is(err, ErrFindings) {
		t.Fatalf("err = %v, want ErrFindings; stderr: %s", err, errOut)
	}
	want := "dangling-edge   store/store   HTTPRoute/store-web   routes to Service/store/legacy, which does not exist"
	if !strings.Contains(out.String(), want) || errOut.Len() != 0 {
		t.Errorf("out:\n%s\nwant a line %q and no stderr, got %q", out, want, errOut)
	}
}
