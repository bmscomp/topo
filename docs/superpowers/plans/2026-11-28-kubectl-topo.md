# kubectl-topo Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A kubectl plugin (`kubectl topo`) that shows a cluster's topology, the applications deployed on it with their components, images, interactions and inferred architecture (one app or all apps), driven by a config file, and that compares two clusters to say whether they are iso and list every gap.

**Architecture:** One read-only pipeline: **collect** (client-go lists → `Resources`) → **build** (group into apps, derive edges, classify roles and architecture pattern → `model.Snapshot`) → **render** (table / tree / json / yaml / mermaid). Compare is a pure function over two `Snapshot`s, which come either from two live kube contexts or from saved snapshot files. Everything after collect is pure and tested with fixtures; no cluster needed for tests.

**Tech Stack:** Go 1.27, `k8s.io/client-go`, `k8s.io/cli-runtime` (`genericclioptions` gives `--context`, `--kubeconfig`, `-n` like kubectl), `github.com/spf13/cobra`, `sigs.k8s.io/yaml`, stdlib `text/tabwriter`. No other dependencies.

**Spec:** The user's request (2026-11-28): topology of a cluster; details of components, images, interactions and possible architecture of deployed apps; one app or all apps by choice; configurable; compare two clusters for iso-ness, gaps and architecture differences.

## Global Constraints

- Binary name `kubectl-topo` (kubectl discovers plugins by the `kubectl-` prefix on `PATH`).
- Strictly read-only: only `get`/`list` verbs. Never read Secret contents; never list Secrets at all (names come from pod-template references).
- Kinds read: Nodes, Namespaces, Deployments, StatefulSets, DaemonSets, CronJobs, Jobs (not owned by a CronJob), Pods (only unfinished ones an operator's custom resource controls, such as a StrimziPodSet), Services, Ingresses, HPAs, NetworkPolicies. ReplicaSets, ConfigMaps, Secrets and PVCs are not listed (images and ConfigMap/Secret/PVC names come from workload templates and operator pods' specs).
- Lists are paginated (`ListOptions.Limit = 500` + `Continue`).
- A `403 Forbidden` on any kind/namespace is a warning on stderr, never a fatal error.
- Exit codes for `compare`: `0` iso, `1` not iso, `2` error (CI friendly).
- Config file: `--config` flag, else `$XDG_CONFIG_HOME/kubectl-topo/config.yaml`, else `~/.config/kubectl-topo/config.yaml`, else built-in defaults. A missing file in the search order is not an error; a missing `--config` path is.

## Commands (user-facing surface)

```
kubectl topo cluster                         # nodes, namespaces, app count per namespace
kubectl topo apps   [-n NS | -A]             # all apps: name, ns, pattern, #components, images
kubectl topo app NAME [-n NS]                # one app: components, images, edges, roles, pattern
kubectl topo snapshot > prod.json            # full Snapshot as JSON, for offline compare
kubectl topo compare A B                     # A/B = kube context name OR snapshot file path
common flags: -o table|tree|json|yaml|mermaid, --config PATH, --context, --kubeconfig
```

## File Structure

```
cmd/kubectl-topo/main.go        entry, calls cli.NewRoot().Execute(), maps exit codes
internal/config/config.go       Config type, Load(path), Default()
internal/model/model.go         Snapshot, ClusterInfo, Node, App, Component, Edge, Role, EdgeType
internal/model/image.go         NormalizeImage
internal/collect/collect.go     Resources type, Collect(ctx, clientset, ns) (Resources, []string warnings)
internal/topo/group.go          GroupApps — which app each workload belongs to
internal/topo/edges.go          Edges — interactions between components
internal/topo/arch.go           Classify roles + Pattern
internal/topo/build.go          Build(Resources, Config) model.Snapshot
internal/compare/compare.go     Diff(a, b, opts) Report
internal/render/render.go       Render(w, v any, format) error + per-format funcs
internal/cli/*.go               cobra commands: root, cluster, apps, app, snapshot, compare
testdata/*.yaml                 fixture manifests (multi-doc) decoded into Resources for tests
internal/testutil/load.go       LoadResources(path) collect.Resources (test helper)
.krew.yaml                      krew plugin manifest
```

## Review Focus

1. **Unlabeled / operator-created workloads** — a workload with no grouping labels must still appear, grouped as app `ns:<namespace>`, not dropped. (Test in Task 3.)
2. **Equivalent image strings** — `nginx`, `docker.io/library/nginx:latest`, `nginx:latest` must compare equal; `@sha256:` digests compare by digest. (Test in Task 2.)
3. **RBAC-limited user** — forbidden on Ingresses (or a namespace) yields a warning and partial output, exit 0. (Test in Task 6.)
4. **Service without selector / ExternalName** — becomes an `external` component with an edge, no panic, no match-everything. (Test in Task 4.)
5. **Compare with different namespaces per env** (`shop-prod` vs `shop-staging`) — `--match-by-name` matches apps ignoring namespace, otherwise every app shows as missing. (Test in Task 7.)

---

### Task 1: Scaffold, model and config

**Files:**
- Create: `go.mod` (module `github.com/bmscomp/kubectl-topo`), `cmd/kubectl-topo/main.go`, `internal/model/model.go`, `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  ```go
  // model
  type Role string     // "entrypoint","frontend","backend","database","cache","queue","worker","job","storage","config","external"
  type EdgeType string // "routes"(ingress→svc), "selects"(svc→workload), "mounts"(workload→cm/secret/pvc),
                       // "calls"(workload→svc, inferred), "scales"(hpa→workload), "allows"(netpol)
  type Component struct { Kind, Name, Namespace string; Role Role; Images []string; Replicas int32; Ports []int32; Exposure string /* ""|"ingress"|"LoadBalancer"|"NodePort" */ }
  func (c Component) Key() string // "Kind/namespace/name"
  type Edge struct { From, To string; Type EdgeType; Inferred bool }
  type App struct { Name, Namespace, Pattern string; Components []Component; Edges []Edge }
  type Node struct { Name, Role, Arch, OS, KubeletVersion string; Ready bool }
  type ClusterInfo struct { Context, Version string; Nodes []Node; Namespaces []string }
  type Snapshot struct { Cluster ClusterInfo; Apps []App; Warnings []string } // json tags lowercase

  // config
  type Config struct {
    GroupBy           []string            `json:"groupBy"`           // ordered label/annotation keys
    ExcludeNamespaces []string            `json:"excludeNamespaces"`
    RolePatterns      map[Role][]string   `json:"rolePatterns"`      // role → image regexes
    InferCalls        bool                `json:"inferCalls"`
    Output            string              `json:"output"`
    Compare           CompareOptions      `json:"compare"`
  }
  type CompareOptions struct { IgnoreTags, IgnoreReplicas, MatchByName bool; IgnoreKinds []string }
  func Default() Config
  func Load(path string) (Config, error) // "" → search order from Global Constraints; file values override Default() field by field
  ```
- Defaults: `GroupBy = ["app.kubernetes.io/part-of","meta.helm.sh/release-name","app.kubernetes.io/instance","app.kubernetes.io/name","app"]`; `ExcludeNamespaces = ["kube-system","kube-public","kube-node-lease"]`; `RolePatterns`: database `postgres|mysql|mariadb|mongo|cassandra|cockroach`, cache `redis|memcached|valkey`, queue `kafka|rabbitmq|nats|pulsar|activemq`, frontend `nginx|httpd|envoy|traefik|haproxy` (only when exposed); `InferCalls = true`; `Output = "table"`.

- [ ] **Step 1: Write failing tests** — `TestDefaultHasGroupBy` (`Default().GroupBy[0] == "app.kubernetes.io/part-of"`), `TestLoadExplicitMissingFileIsError` (`Load("/nope.yaml")` → error mentioning the path), `TestLoadSearchOrderMissingIsDefault` (`XDG_CONFIG_HOME` and `HOME` set to empty temp dirs → `Load("")` returns `Default()`, nil err), `TestLoadOverridesOnlyGivenFields` (temp file with `output: json` → `Output=="json"` and `GroupBy` still default), `TestLoadInvalidYAML` (returns error mentioning the path).
- [ ] **Step 2: Run** `go test ./internal/config/...` → FAIL (undefined).
- [ ] **Step 3: Implement** `model.go`, `config.go` (unmarshal file over a `Default()` copy with `sigs.k8s.io/yaml`), and a `main.go` that prints `kubectl-topo` version.
- [ ] **Step 4: Run** `go test ./... && go build ./cmd/kubectl-topo` → PASS.
- [ ] **Step 5: Commit** `feat: scaffold model and config`

### Task 2: Image normalization

**Files:** Create `internal/model/image.go`; Test `internal/model/image_test.go`

**Interfaces:**
- Produces: `type Image struct{ Registry, Repo, Tag, Digest string }`; `func NormalizeImage(s string) Image`; `func (i Image) String() string` (`registry/repo:tag` or `registry/repo@digest`); `func (i Image) Equal(o Image, ignoreTag bool) bool`.

- [ ] **Step 1: Failing table test** `TestNormalizeImage`:
  | in | String() |
  |---|---|
  | `nginx` | `docker.io/library/nginx:latest` |
  | `nginx:1.27` | `docker.io/library/nginx:1.27` |
  | `bitnami/redis:7` | `docker.io/bitnami/redis:7` |
  | `ghcr.io/a/b:v1` | `ghcr.io/a/b:v1` |
  | `localhost:5000/x` | `localhost:5000/x:latest` |
  | `x@sha256:abc` | `docker.io/library/x@sha256:abc` |
  Plus `TestImageEqualIgnoreTag` (`nginx:1.26` vs `nginx:1.27` equal only with `ignoreTag=true`).
- [ ] **Step 2: Run** `go test ./internal/model/ -run Image` → FAIL.
- [ ] **Step 3: Implement.** Registry = first segment if it contains `.` or `:` or is `localhost`; else `docker.io`, and a single-segment repo gets `library/`.
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: image normalization`

### Task 3: Fixtures, app grouping and component extraction

**Files:**
- Create: `internal/collect/collect.go` (only the `Resources` type in this task), `internal/testutil/load.go`, `internal/topo/group.go`, `testdata/shop.yaml`, `testdata/unlabeled.yaml`
- Test: `internal/topo/group_test.go`

**Interfaces:**
- Produces:
  ```go
  type Resources struct {
    Version string; Context string
    Nodes []corev1.Node; Namespaces []corev1.Namespace
    Deployments []appsv1.Deployment; StatefulSets []appsv1.StatefulSet; DaemonSets []appsv1.DaemonSet
    CronJobs []batchv1.CronJob; Jobs []batchv1.Job
    Services []corev1.Service; Ingresses []networkingv1.Ingress
    HPAs []autoscalingv2.HorizontalPodAutoscaler; NetworkPolicies []networkingv1.NetworkPolicy
  }
  func testutil.LoadResources(t *testing.T, path string) collect.Resources // decode multi-doc YAML via scheme.Codecs.UniversalDeserializer()
  func topo.GroupApps(r collect.Resources, cfg config.Config) map[string]*model.App // key "ns/appName"
  ```
- Fixture `shop.yaml` (namespace `shop`, all labelled `app.kubernetes.io/part-of: shop`): Ingress `web` → Service `frontend` → Deployment `frontend` (`nginx:1.27`); Service `api` → Deployment `api` (`ghcr.io/acme/api:2.1`, env `DB_HOST=postgres`, `CACHE_URL=redis://redis:6379`, `envFrom` ConfigMap `api-config`, Secret `api-db`); StatefulSet `postgres` (`postgres:16`, PVC template `data`) + Service `postgres`; Deployment `redis` (`redis:7`) + Service `redis`; Deployment `worker` (`ghcr.io/acme/worker:2.1`, no Service, env `AMQP=amqp://rabbitmq:5672`); StatefulSet `rabbitmq` (`rabbitmq:3`) + Service `rabbitmq`; CronJob `report`; HPA `api`.
- Fixture `unlabeled.yaml`: Deployment `lonely` in namespace `misc` with no labels; Deployment `dns` in `kube-system`.

- [ ] **Step 1: Failing tests:** `TestGroupShop` — one app `shop/shop` with component keys exactly `{Deployment/shop/frontend, Deployment/shop/api, StatefulSet/shop/postgres, Deployment/shop/redis, Deployment/shop/worker, StatefulSet/shop/rabbitmq, CronJob/shop/report, Service/shop/{frontend,api,postgres,redis,rabbitmq}, Ingress/shop/web, ConfigMap/shop/api-config, Secret/shop/api-db, PersistentVolumeClaim/shop/data, HorizontalPodAutoscaler/shop/api}`; `api` component `Images == ["ghcr.io/acme/api:2.1"]`. `TestGroupUnlabeledFallsBackToNamespace` — app `misc/ns:misc` contains `Deployment/misc/lonely`; nothing from `kube-system` (excluded).
- [ ] **Step 2: Run** `go test ./internal/topo/ -run Group` → FAIL.
- [ ] **Step 3: Implement.** Workloads take the app from the first `GroupBy` key found in labels, then annotations, else `ns:<namespace>`. Services/Ingresses/HPAs join the app of the workload they target (selector / backend / scaleTargetRef), falling back to their own labels. ConfigMaps/Secrets/PVCs are added from pod-template references only. Images normalized via Task 2 (init containers included).
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: group workloads into apps`

### Task 4: Interactions (edges)

**Files:** Create `internal/topo/edges.go`; Test `internal/topo/edges_test.go`; add a selector-less Service `payments` (ExternalName `pay.example.com`) to `testdata/shop.yaml`, referenced by `api` env `PAY_URL=https://payments`.

**Interfaces:**
- Consumes: `GroupApps` output, `collect.Resources`.
- Produces: `func Edges(app *model.App, r collect.Resources, cfg config.Config) []model.Edge` (sorted by From, To, Type; deduplicated).

- [ ] **Step 1: Failing test** `TestEdgesShop` asserts the set contains:
  `Ingress/shop/web→Service/shop/frontend routes`, `Service/shop/api→Deployment/shop/api selects`, `Deployment/shop/api→ConfigMap/shop/api-config mounts`, `Deployment/shop/api→Secret/shop/api-db mounts`, `StatefulSet/shop/postgres→PersistentVolumeClaim/shop/data mounts`, `HorizontalPodAutoscaler/shop/api→Deployment/shop/api scales`, `Deployment/shop/api→Service/shop/postgres calls inferred`, `Deployment/shop/api→Service/shop/redis calls inferred`, `Deployment/shop/worker→Service/shop/rabbitmq calls inferred`, `Deployment/shop/api→Service/shop/payments calls inferred`; and `Service/shop/payments` has **no** `selects` edge and has `Role=="external"` after Task 5. `TestEdgesInferOff` — with `InferCalls=false` no `calls` edges.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** `selects` = Service selector is non-empty and is a subset of the workload's pod-template labels in the same namespace. `calls` = env values / args containing a Service name as a whole host token (`name`, `name.ns`, `name.ns.svc[.cluster.local]`, optionally with `:port` or `scheme://`), regex `(^|[/@:=\s])NAME(\.NS(\.svc(\.cluster\.local)?)?)?([:/]|$)`. NetworkPolicy ingress rules add `allows` edges between selected workloads.
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: derive component interactions`

### Task 5: Roles, architecture pattern, Build

**Files:** Create `internal/topo/arch.go`, `internal/topo/build.go`; Test `internal/topo/arch_test.go`, `internal/topo/build_test.go`

**Interfaces:**
- Produces: `func ClassifyRoles(app *model.App, cfg config.Config)` (sets `Component.Role`, `Exposure`); `func Pattern(app model.App) string`; `func Build(r collect.Resources, cfg config.Config) model.Snapshot` (apps sorted by namespace, name; components by Key).
- Role rules, first match wins: image matches `RolePatterns[database|cache|queue]` → that role; workload exposed via Ingress/LoadBalancer/NodePort → `entrypoint` (or `frontend` if image matches frontend pattern); CronJob/Job → `job`; workload with no Service selecting it → `worker`; other workload → `backend`; Service without selector → `external`; ConfigMap/Secret → `config`; PVC → `storage`.
- Pattern rules, first match wins (workloads only): 1 workload → `monolith`; has `queue` role and ≥1 `worker` → `event-driven`; ≥4 backend/entrypoint workloads with ≥3 `calls` edges between them → `microservices`; has entrypoint/frontend + database (backend optional) → `n-tier`; else `custom`.

- [ ] **Step 1: Failing tests:** `TestRolesShop` (frontend=`frontend`, api=`backend`, postgres=`database`, redis=`cache`, rabbitmq=`queue`, worker=`worker`, report=`job`, payments svc=`external`); `TestPatternShop == "event-driven"`; `TestPatternMonolith` (single Deployment app); `TestPatternNTier` (shop fixture minus worker and rabbitmq); `TestBuildSorted` (`Build` on shop+unlabeled → apps `[misc/ns:misc, shop/shop]`, `Cluster.Version` copied).
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** `Build` = `GroupApps` → per app `Edges`, `ClassifyRoles`, `Pattern`; nodes mapped with role from `node-role.kubernetes.io/*` label, arch/os from `kubernetes.io/arch|os`.
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: classify roles and infer architecture`

### Task 6: Collector (live cluster)

**Files:** Modify `internal/collect/collect.go`; Test `internal/collect/collect_test.go`

**Interfaces:**
- Produces: `func Collect(ctx context.Context, cs kubernetes.Interface, namespace string) (Resources, []string, error)` — `namespace==""` means all; returns warnings for forbidden kinds; error only for connection-level failure (e.g. server version call fails).

- [ ] **Step 1: Failing tests** with `k8s.io/client-go/kubernetes/fake`: `TestCollectLists` (fake seeded with one Deployment + one Service → both present); `TestCollectForbiddenIsWarning` (reactor returns `apierrors.NewForbidden` for `ingresses` → nil error, `Ingresses` empty, one warning containing `ingresses`); `TestCollectSkipsCronJobOwnedJobs`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** one generic paginated `listAll` helper per kind (Limit 500 + Continue); `Version` from `cs.Discovery().ServerVersion()`.
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: collect resources from cluster`

### Task 7: Compare

**Files:** Create `internal/compare/compare.go`; Test `internal/compare/compare_test.go`

**Interfaces:**
- Produces:
  ```go
  type GapKind string // "missing_in_a","missing_in_b","changed"
  type Gap struct { Scope, Path string; Kind GapKind; A, B string } // Scope: "cluster","app","component","image","edge","pattern","replicas"
  type Report struct { Iso bool; Gaps []Gap; Summary map[string]int /* Scope → count */ }
  func Diff(a, b model.Snapshot, o config.CompareOptions) Report
  ```
- Definition of **iso**: same set of apps; per app same pattern, same component (Kind, Name) set, same normalized images (repo only when `IgnoreTags`), same replicas (skipped when `IgnoreReplicas`), same edge set (edges compared by `Kind/name` ignoring namespace). Cluster-level differences (version, node count, node arch) are reported as gaps but **do not** break iso — architecture iso is about applications.
- Matching key: `namespace/name`; with `MatchByName`, `name` only (namespaces stripped from all keys).

- [ ] **Step 1: Failing tests:** `TestDiffIdentical` (shop vs shop → `Iso`, no app gaps); `TestDiffImageTag` (api `2.1` vs `2.2` → one `image changed` gap `A=…:2.1 B=…:2.2`; `IgnoreTags` → iso); `TestDiffMissingComponent` (B without redis → `component missing_in_b Deployment/redis`, plus edge gap, plus `Iso=false`); `TestDiffPatternChange` (B without worker+rabbitmq → `pattern changed event-driven→n-tier`); `TestDiffMatchByName` (same app in `shop-prod` vs `shop-staging` → not iso without flag, iso with it); `TestDiffClusterVersionNotBreakingIso`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** with set differences over sorted keys so `Gaps` order is deterministic.
- [ ] **Step 4: Run** → PASS. **Step 5: Commit** `feat: compare two cluster snapshots`

### Task 8: Renderers

**Files:** Create `internal/render/render.go`; Test `internal/render/render_test.go` with golden files in `internal/render/testdata/*.golden` (update via `-update` flag).

**Interfaces:**
- Produces: `func Render(w io.Writer, v any, format string) error` where `v` is `model.Snapshot` (cluster view / apps list), `model.App` (single app), or `compare.Report`. Formats: `table`, `tree`, `json`, `yaml`, `mermaid`. Unknown format → error listing valid ones. `mermaid` for `Report` = two subgraphs, gap components styled red.
- Table columns — apps: `NAMESPACE NAME PATTERN COMPONENTS ENTRYPOINTS IMAGES`; app: `KIND NAME ROLE IMAGES REPLICAS EXPOSURE` then an `INTERACTIONS` section `FROM → TO TYPE` (inferred edges suffixed `(inferred)`); report: `SCOPE PATH KIND A B` then `ISO: yes|no`.

- [ ] **Step 1: Failing golden tests** `TestRenderAppTable`, `TestRenderAppMermaid`, `TestRenderAppsTree`, `TestRenderReportTable`, `TestRenderUnknownFormat`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement** (`tabwriter` for tables, `json.MarshalIndent`, `sigs.k8s.io/yaml`; mermaid `graph LR` with node id = Key sanitized to `[A-Za-z0-9_]`).
- [ ] **Step 4: Run** `go test ./internal/render/ -update` once, inspect goldens by eye, then `go test ./internal/render/` → PASS. **Step 5: Commit** `feat: output renderers`

### Task 9: CLI wiring

**Files:** Create `internal/cli/root.go`, `cluster.go`, `apps.go`, `app.go`, `snapshot.go`, `compare.go`; modify `cmd/kubectl-topo/main.go`; Test `internal/cli/cli_test.go`

**Interfaces:**
- Consumes: `config.Load`, `collect.Collect`, `topo.Build`, `compare.Diff`, `render.Render`.
- Produces: `func NewRoot(streams genericiooptions.IOStreams, newClient func(context string) (kubernetes.Interface, error)) *cobra.Command` — `newClient` injectable so tests use the fake clientset. `-o` defaults to `cfg.Output`. `compare A B`: an argument that is an existing file path is read as a snapshot JSON, otherwise treated as a kube context name. `compare` flags `--ignore-tags --ignore-replicas --match-by-name` override config. `main` maps: not iso → exit 1, error → exit 2.
- `app NAME` not found → error `app "NAME" not found; available: a, b, c`.

- [ ] **Step 1: Failing tests:** `TestAppsCommandTable` (fake client seeded from `shop.yaml` → output contains `shop` and `event-driven`); `TestAppNotFound`; `TestCompareSnapshotFiles` (two temp snapshot files differing in one tag → exit code 1, output contains `image`); `TestCompareFileAndContext`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: Manual check** against a kind cluster: `kind create cluster --name a && kubectl apply -f testdata/shop.yaml && go build -o ~/go/bin/kubectl-topo ./cmd/kubectl-topo && kubectl topo apps && kubectl topo app shop -n shop -o mermaid` → shows `shop` app, pattern `event-driven`; then `kind create cluster --name b`, apply a copy with `redis:6`, `kubectl topo compare kind-a kind-b` → exit 1 with one image gap.
- [ ] **Step 6: Commit** `feat: kubectl topo commands`

### Task 10: Packaging and docs

**Files:** Create `README.md` (install, commands, config reference with a full example `config.yaml`, RBAC: a read-only `ClusterRole` listing exactly the kinds in Global Constraints), `.krew.yaml`, `Makefile` (`build`, `test`, `release` cross-compiling darwin/linux/windows × amd64/arm64).

- [ ] **Step 1:** Write files. **Step 2: Run** `make test build` → PASS; `kubectl krew install --manifest=.krew.yaml --archive=dist/kubectl-topo_darwin_arm64.tar.gz && kubectl topo --help` → help text shown.
- [ ] **Step 3: Commit** `docs: readme, rbac, krew manifest`

---

## Deliberately out of scope (v1)

Live traffic-based interactions (service mesh / eBPF), a web UI, Graphviz DOT output, CRD/operator-specific grouping, watching for changes. Each can be added later as another collector or renderer without changing `model.Snapshot`.
