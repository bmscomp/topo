# topo: review and plan for a more advanced topology tool

Date: 2026-11-29. Baseline: `af1b9dd` (63 commits, ~4.7k lines of Go, `go vet` and `go test ./...` clean).

This is a roadmap, not a task-by-task plan. Each phase below is sized to become one
`superpowers:writing-plans` plan (TDD tasks, exact files) when it is picked up.

## 1. Review of what exists

### What is solid (keep it)

- **One pure pipeline.** collect → `topo.Build` → `model.Snapshot` → render / `compare.Diff`.
  Everything after collect is pure and fixture-tested (`testdata/*.yaml`, golden files). Every
  feature below plugs into this pipeline instead of beside it.
- **Read-only and RBAC-tolerant.** Only `list`, Secrets never listed, a 403 is a warning
  (`collect.listAll`). That is the product's trust story; no phase below breaks it by default.
- **Deterministic output.** Sorted apps, components and edges, `[]` never `null`. Compare and
  golden tests depend on this; new fields must keep it.
- **Honest docs.** Every shortcut is a `shortcut:` comment and listed in
  `docs/overview.md#known-limits`. The roadmap below is largely "retire those shortcuts".
- **Small dependency set.** cobra, client-go, cli-runtime, sigs.k8s.io/yaml. Keep it that way.

### Findings (ranked)

1. **Snapshot has no schema version** (`internal/model/model.go:78`) while snapshot files are
   decoded with `DisallowUnknownFields` (`internal/cli/compare.go:83`). The first field any
   phase below adds to `Snapshot`, `App`, `Component` or `Edge` makes every *older* binary
   reject *new* snapshot files with "not a snapshot file". In CI, where the prod snapshot and the
   staging job often run different topo versions, that is a hard break. Fix before anything else.
2. **Collection is sequential** (`internal/collect/collect.go:46` on): 12 kinds, one after the
   other, and `compare ctxA ctxB` collects the two clusters one after the other too. On a large
   cluster most of the wall time is waiting on the API server. `golang.org/x/sync` is already in
   `go.sum`; an `errgroup` per kind (and per side in compare) is a small change.
3. **Regexes compiled in hot paths.** `refersTo` compiles one regex per candidate token
   (`internal/topo/edges.go:164`), and `ClassifyRoles` recompiles every role pattern per app
   (`internal/topo/arch.go:28`). Fine at 20 apps, visible at thousands of workloads. Compile role
   patterns once in `Build`; for `refersTo` cache by `(name, ns, same-namespace)`.
4. **Dangling edges.** A `scales` edge is emitted to whatever `scaleTargetRef` names
   (`internal/topo/edges.go:68`), even when no such component exists (an HPA on an Argo
   Rollout, or on a deleted Deployment). Renderers then draw a node that is not in the component
   list. This is also a real misconfiguration worth reporting (see Phase 3 `check`).
5. **Operator workloads come from one pod** and **Argo Rollouts are invisible**
   (`internal/collect/collect.go` `OperatorOwned`, `internal/topo/group.go` `workloads`). Both
   are documented; both are the most common "why is my app missing a component" answer on
   real clusters. Phase 2 retires the Rollouts one; the operator one is parked.
6. **NetworkPolicy reading is narrow** (`internal/topo/edges.go`, the `shortcut:` on
   `namespaceSelector`): only same-namespace ingress `podSelector` peers. Namespace labels are
   already collected, so cross-namespace peers need no new API call.
7. **Main container is the first one** (`ClassifyRoles`); the
   `kubectl.kubernetes.io/default-container` annotation is already in `ObjectMeta`. One-line
   class of fix, but changes roles, so it needs a golden update and a changelog note.

Nothing found that loses data or leaks Secrets. The default watermark key is public by design
and documented.

## 2. Direction

"More advanced" should mean **a more faithful graph and more questions answered from it**, not
a different product. Three rules carry over from the existing design:

- Read-only, list-only, 403-tolerant. Anything that needs more RBAC is opt-in and degrades to a
  warning.
- Pure over `Snapshot` wherever possible: new analysis takes a `Snapshot`, so it works on live
  clusters and on saved files alike, and is tested without a cluster.
- New fields are additive and versioned (finding 1).

Explicitly **not** planned (keep the current non-goals): agents, CRD installs, writes, and
reading Secret or ConfigMap contents. Observed traffic stays out unless decided otherwise (see
Open decisions).

## 3. Phases

Ordered by value per line of code. Each phase is shippable on its own.

### Phase 0: groundwork (do first, small)

**Status 2026-11-29: done**, with these changes against the list below:
- Regex caching was dropped. A profile of `BenchmarkBuild` (2,000 workloads) put regex compiles at
  3%. Half of the time was `workload.selects` building a `labels.Selector` for every
  Service×workload pair. A plain map match replaced it: 24M → 200k allocs, ~0.7 s → ~0.4 s.
- Collecting the two sides of a live/live `compare` in parallel is not done. `newClient` writes
  the shared `--context` flag, so it needs clients built one at a time first. That only doubles
  speed, against 12 kinds already listed at once.
- `Dangling` is set only on `routes` and `scales` edges, the two whose targets topo lists.
  ConfigMaps, Secrets and PVCs are never listed, so a `mounts` target cannot be checked.

- `Snapshot.SchemaVersion int` (`json:"schemaVersion"`), written as `1`. Reader: accept equal
  or lower; for a higher version, decode without `DisallowUnknownFields` and warn "written by a
  newer topo, unknown fields ignored". Keep the strict decode for "is this a snapshot at all"
  (version present, or the current cluster-version/apps check).
- Parallel collect with `errgroup`; keep the first-hard-error and 403-as-warning semantics,
  and keep warnings in a stable order (sort them, or collect per kind and join in kind order).
- Compile role patterns once; memoize `refersTo` regexes.
- Drop or flag edges whose target is not a component (finding 4): keep them in the model with
  `Dangling: true` rather than silently dropping, so Phase 3 can report them.
- Tests: snapshot round-trip with a future version, collect with a fake clientset returning a
  403 on one kind under parallelism (`go test -race`), a benchmark on a generated 2k-workload
  fixture for `Build` to keep the regex win honest.

### Phase 1: a more faithful graph from built-in kinds (no new RBAC)

- **NetworkPolicy, full read. Done 2026-11-29:** `namespaceSelector` (matched against collected
  namespace labels), combined `namespaceSelector`+`podSelector`, and egress rules. Cut in the
  doing: `ipBlock` pseudo-components (CIDRs differ per cluster, so every one would be a compare
  gap) and edges for rules with no peers (allow-all, an edge from every workload says nothing).
- **Default container annotation** for roles.
- **Ports. Done 2026-11-29, changed in review:** instead of checking `calls` edges against
  ports (it needs ports parsed out of env text and only fires when a value has one), each
  `selects` edge carries `closedPorts`, the Service target ports its workload does not declare,
  and `check` reports them as `service-port-closed`. `compare.ports` (config only, off by
  default) compares component ports, in any order.

### Phase 2: custom resources, discovery-gated

**Status 2026-11-29: done**, scoped in review to HTTPRoute and GRPCRoute (no `Gateway` objects,
no TLS/TCP routes) and Rollouts from `spec.template` (`workloadRef` is a documented shortcut),
read with client-go's dynamic client, a 404 meaning the CRD is not installed. The
default-container annotation shipped with it. Open decision 3 was settled with a warning, not a
schema bump: `compare` warns when its two sides have different `schemaVersion`s.

Use the dynamic client (already in client-go) and discovery: a kind whose CRD is absent is
skipped silently, a 403 is a warning as today. Plain Go per kind, no rule engine.

- **Gateway API** (`HTTPRoute`, `GRPCRoute`, `TLSRoute` → `Gateway`): `routes` edges and
  `exposure: gateway`. This is where ingress is going; today it is invisible.
- **Argo Rollouts** as a workload kind (template from `spec.template` or `spec.workloadRef`),
  which retires the "Rollouts are invisible" limit and clears the dangling HPA edges on them.

### Phase 3: `kubectl topo check [A]` (pure over Snapshot)

**Status 2026-11-29: done** as specified below (`internal/check`, `internal/cli/check.go`).

Takes the same live-or-file argument `compare` resolves (`root.side`), so it runs in CI on
snapshots. Prints findings through the existing renderers; exits `0` clean, `1` any finding, `2`
error. No severities, no `--fail-on`, no per-rule config until someone needs to silence one.
Rules are those the snapshot already answers:

- dangling edges (`routes` to a missing Service, `scales` to a missing workload);
- a Service with a selector that selects no workload;
- an image on `:latest` (the normalized form gives untagged images `:latest`, so one check covers both).

The port rule (`service-port-closed`) was added with Phase 1.

### Phase 4: accepted gaps

`compare.accept` in config (and `--accept FILE`): gap paths (globs) that do not break iso, each
with a reason. Today the only escape hatches are `ignoreKinds`, `ignoreTags`, `ignoreReplicas`,
which are too coarse for "staging has no HPA, on purpose".

**Status: done** as `compare.accept` only: `--config` already picks the file, so no `--accept`.
Matching gaps move to the report's `accepted` list and are counted after `ISO:`; an entry that
matches nothing is not warned about.

### Parked

Cut in review: each waits for a user asking, with what to try meanwhile.

- `-o html` and published JSON Schemas: mermaid and dot already render in GitHub, docs sites and
  Graphviz.
- `impact` and `path` commands: `-o json | jq` over `edges` answers both.
- N-way compare: run `compare BASELINE X` once per cluster.
- OpenShift Route, Istio VirtualService/ServiceEntry: same shape as Gateway API when asked for.
- Operator custom resources as the component (retires "read from one pod"): needs their CRs'
  RBAC and a per-operator mapping; the one-pod shortcut is documented.
- EndpointSlices for selector-less Services: they stay `external`.
- Compare scopes beyond ports (resources, probes, securityContext, env names): a manifest diff
  already covers configuration, as the docs say.
- Health overlay (`--status`): topo does not report health, by design; `kubectl get` does.
- More `check` rules (exposed workload without a NetworkPolicy, single-replica database, no PVC):
  opinions rather than defects; add only with a way to silence them.
- Parallel collection of the two sides of a live/live compare (see Phase 0 status).

## 4. Open decisions (need the maintainer's call)

1. **Observed traffic.** Importing Hubble/Istio/flow-log data would turn inferred `calls` into
  observed ones, but it breaks the "specs only, no traffic" non-goal and adds a heavy
  dependency surface. Recommendation: no, or an `--edges FILE` import of a plain
  `from,to` CSV that any exporter can produce, with no client for any mesh.
2. **Phase 2 RBAC.** Reading CRs needs `list` on those groups. Recommendation: discovery-gated
  and 403-tolerant as today, documented with a ready-made ClusterRole in `docs/guide.md`.
3. **Role and key changes are compare-breaking.** Phase 1 (default container) changes roles and
  Phase 2 (Rollouts) adds components, so an old snapshot compared with a new live cluster shows
  spurious gaps. Recommendation: ship them in one minor release with `schemaVersion: 2` and a
  warning when the two sides' versions differ.

## 5. Suggested order

Phase 0 → Phase 3 `check` → Phase 1 (then the port rule) → Phase 2 → Phase 4: all done; what is left is parked.
