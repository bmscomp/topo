# Overview

What kubectl-topo is for, the model it builds from a cluster, and where that model stops.
Commands, flags, configuration and RBAC are in the [README](../README.md). How to use topo
well is in the [guide](guide.md), and full walkthroughs are in the [examples](examples.md).

- [The problem](#the-problem) · [The idea](#the-idea) · [What the model looks like](#what-the-model-looks-like) ·
  [How it works](#how-it-works) · [What topo does not do](#what-topo-does-not-do) ·
  [Known limits](#known-limits)

## The problem

A Kubernetes cluster is a flat list of resources. `kubectl get` returns Deployments, Services,
ConfigMaps and CronJobs by kind and by name, hundreds or thousands of them. Nothing in that list
says which of them form one application, which component talks to which, or what architecture
they add up to. That knowledge lives in Helm charts, in diagrams drawn a year ago, and in the
heads of the people who wrote them.

The same gap shows up between environments. Staging is meant to look like prod, and slowly stops:
a hotfix image on one side, a replica count changed during an incident, a CronJob deleted, a
ConfigMap added. Each change is small and nothing reports it. "Is staging like prod?" is answered
by reading YAML from both clusters side by side. That is slow, and a raw diff of live objects is
mostly noise: status, defaults, resource versions, managed fields.

## The idea

topo reads the cluster and builds a model of it. It never writes.

1. **List** a fixed set of resource kinds.
2. **Group** workloads, and the objects around them, into apps.
3. **Draw edges** between components: what routes to, selects, mounts, scales, allows or calls what.
4. **Classify** each component's role: `database`, `cache`, `queue`, `frontend`, `entrypoint`,
   `backend`, `worker`, `job`, `config`, `storage` or `external`.
5. **Infer** an architecture pattern for each app: `monolith`, `event-driven`, `microservices`,
   `n-tier` or `custom`.
6. **Save** the model as a snapshot, a JSON file you can compare with another cluster, or with the
   same cluster at another time.

`cluster`, `apps` and `app NAME` show the model, from nodes and app counts down to one app's
components and edges. `snapshot` writes step 6, and `compare A B` lists every difference between
two models, each read from a live context or a snapshot file ([commands](../README.md#commands)).

Two clusters are **iso** when their applications match: the same apps, and in each app the same
components, images, replicas, edges, roles, exposure and pattern. Cluster-level facts (Kubernetes
version, node count, node architectures) are listed when they differ but do not break iso. A
three-node staging can run the same architecture as a twelve-node prod, and the architecture is
what topo compares.

The model is about structure, not configuration. It records that `api` runs
`ghcr.io/acme/api:2.1` with two replicas and calls `postgres`. It does not record api's resource
limits or what its ConfigMap holds. See [What topo does not do](#what-topo-does-not-do).

## What the model looks like

The sample app from [testdata/shop.yaml](../testdata/shop.yaml) on a kind cluster, cut where
marked with `...` ([full output](examples.md#2-what-does-the-shop-app-look-like-and-how-do-its-parts-talk)):

```text
$ kubectl topo app shop -n shop
APP:       shop/shop
PATTERN:   event-driven

KIND                      NAME         ROLE       IMAGES                          REPLICAS   EXPOSURE
...
Deployment                api          backend    ghcr.io/acme/api:2.1            2          -
Deployment                frontend     frontend   docker.io/library/nginx:1.27    2          ingress
Deployment                redis        cache      docker.io/library/redis:7       1          -
Deployment                worker       worker     ghcr.io/acme/worker:2.1         3          -
...
StatefulSet               postgres     database   docker.io/library/postgres:16   1          -
StatefulSet               rabbitmq     queue      docker.io/library/rabbitmq:3    1          -

INTERACTIONS
FROM                          →   TO                           TYPE
Deployment/api                →   ConfigMap/api-config         mounts
Deployment/api                →   Secret/api-db                mounts
Deployment/api                →   Service/payments             calls (inferred)
Deployment/api                →   Service/postgres             calls (inferred)
Deployment/api                →   Service/redis                calls (inferred)
Deployment/worker             →   Service/rabbitmq             calls (inferred)
HorizontalPodAutoscaler/api   →   Deployment/api               scales
Ingress/web                   →   Service/frontend             routes
Service/api                   →   Deployment/api               selects
Service/frontend              →   Deployment/frontend          selects
Service/postgres              →   StatefulSet/postgres         selects
Service/rabbitmq              →   StatefulSet/rabbitmq         selects
Service/redis                 →   Deployment/redis             selects
StatefulSet/postgres          →   PersistentVolumeClaim/data   mounts
```

Every workload has a role, and `frontend` is exposed through an Ingress. The interactions are
typed: `routes`, `selects`, `mounts` and `scales` are read from the objects' specs, and
`calls (inferred)` are topo's guesses from env values. The app is `event-driven` because it has a
queue (`rabbitmq`) and a worker (`worker`, which no Service selects).

## How it works

Enough detail to know when to trust the output, and which
[configuration](../README.md#configuration) key to change when it is wrong.

### What it reads

topo uses the same kubeconfig, context and `--as` flags as kubectl. It asks the API server for
its version and lists exactly these kinds, 500 items at a time:

- Nodes and Namespaces
- Deployments, StatefulSets, DaemonSets, CronJobs and Jobs
- Pods
- Services and Ingresses
- HorizontalPodAutoscalers and NetworkPolicies
- where their CRDs are installed: Gateway API HTTPRoutes and GRPCRoutes, and Argo Rollouts. A
  cluster without the CRD answers 404 and the kind is skipped without a warning

Some of that is dropped straight away:

- Jobs created by a CronJob: the CronJob stands for them.
- Pods, except unfinished ones whose controller is not a ReplicaSet, StatefulSet, DaemonSet, Job
  or Node: in practice an operator's custom resource (Strimzi's StrimziPodSet, CloudNativePG's
  Cluster), or a legacy ReplicationController. Pods of a ReplicaSet, StatefulSet, DaemonSet or Job
  are already represented by their owner, and mirror pods, whose controller is their Node, are
  not workloads.
- The `default/kubernetes` Service, which is the API server on every cluster.
- Everything in `excludeNamespaces` (by default `kube-system`, `kube-public` and
  `kube-node-lease`), unless you ask for that namespace with `-n`.

topo never lists Secrets, ConfigMaps, PersistentVolumeClaims, ReplicaSets, Endpoints or custom
resources. ConfigMap, Secret and PVC names come from the pod templates that reference them:
volumes, projected volumes, `envFrom`, `env[].valueFrom` and StatefulSet `volumeClaimTemplates`.
A ConfigMap that nothing references does not appear, and one that is referenced but missing does.
Secret contents are never read, and the [ClusterRole](../README.md#rbac) grants nothing on Secrets.

Pod templates are read in full, env values included, because calls are inferred from them. The
values are not kept. A snapshot holds the context name, the Kubernetes version, the nodes (name,
role, architecture, OS, kubelet version, ready), the namespace list, each app's pattern,
components (kind, name, namespace, role, images, replicas, ports, exposure) and edges, and any
warnings.

A kind you may not list is skipped with a warning on stderr, and the command carries on with what
it could read. The warnings are saved in the snapshot's `warnings` field too, but `compare` does
not look at them: a side that could not list Deployments looks like a side with no Deployments.
Before you trust a compare, check stderr for a live side and the `warnings` field of a snapshot
file, which compare does not print.

### Grouping into apps

A workload belongs to the app named by the first `groupBy` key it carries, checking labels before
annotations for each key. The default keys, in order, are `app.kubernetes.io/part-of`,
`meta.helm.sh/release-name`, `app.kubernetes.io/instance`, `app.kubernetes.io/name` and `app`.
They are read from the workload's own metadata (the Deployment's labels), not from its pod
template.

A workload with none of the keys goes into the app `ns:<namespace>`, so nothing is dropped. On a
kind cluster, the storage provisioner shows up this way as `ns:local-path-storage`, and an
unlabeled Deployment in namespace `misc` shows up as `ns:misc` until it gets a `part-of` label.

The other objects follow the workloads:

- A Service joins the app of a workload its selector picks, else its own labels decide.
- An Ingress joins the app of a Service it routes to, else its own labels decide.
- An HPA joins the app of its scale target, else its own labels decide.
- A ConfigMap, Secret or PVC joins every app whose workloads reference it.

An operator's custom resource that owns pods directly, such as a StrimziPodSet, becomes one
component with the owner's kind and name. Its replicas are its unfinished pod count, and its spec
is that of its alphabetically first pod. Services select it only by the labels all of its pods
share, so a failover that moves a per-pod label such as `cnpg.io/instanceRole` does not change the
graph.

The keys decide everything downstream, because roles, patterns and compare all work per app. With
`app.kubernetes.io/name` put before `part-of`, the shop namespace splits into eight apps: one per
workload, plus one for the ExternalName Service `payments`, which has no workload to follow
([example 4](examples.md#4-workloads-named-nsnamespace-and-how-to-group-them)).

### Edges

Every edge starts at a component of the app and may end in another app. The edges carry three
kinds of evidence:

| Edge | From → to | Read from | Evidence |
| --- | --- | --- | --- |
| `routes` | Ingress → Service | the Ingress default backend and HTTP paths | spec |
| `selects` | Service → workload | the Service selector against pod template labels, same namespace | spec |
| `mounts` | workload → ConfigMap, Secret or PVC | volumes, `envFrom`, `valueFrom`, `volumeClaimTemplates` | spec |
| `scales` | HPA → workload | `scaleTargetRef` | spec |
| `allows` | workload → workload | NetworkPolicy ingress rules | permission |
| `calls` | workload → Service | container env values and args | guess |

**Spec edges** are facts about what the objects declare. They do not check that the target exists
or that traffic flows: an Ingress pointing at a deleted Service keeps its `routes` edge. Two cases
are checked, because topo lists their targets: a `routes` edge to a Service and a `scales` edge to
a workload that the cluster does not have are marked `(target missing)` in tables and trees and
`"dangling": true` in JSON and YAML. A Gateway API route's backend in another namespace is not
checked: with `-n` that namespace is not read. ConfigMaps, Secrets and PVCs are not listed, so a `mounts` edge to a missing one is not
marked. `mounts` covers env references as well as volume mounts.

**`allows` edges** say a NetworkPolicy lets one workload's pods reach another's. They say nothing
about whether that traffic happens, nor whether the other side's policies also let it through.
An ingress rule gives an edge from each workload its `from` peers pick to each workload the
policy selects; an egress rule gives one from each selected workload to each workload its `to`
peers pick. A `podSelector` alone picks pods in the policy's namespace. A `namespaceSelector`
picks the namespaces whose labels match (`kubernetes.io/metadata.name` names one), and with a
`podSelector` too only those pods there. An `ipBlock` peer picks no workload, and a rule with no
peers (allow everyone) gives no edge. An egress rule to cluster DNS therefore draws an edge to
the DNS workload in `kube-system`, though that namespace's apps are excluded.

**`calls` edges** are guesses, and every format marks them: `calls (inferred)` in tables and
trees, `"inferred": true` in JSON and YAML, a dotted arrow in Mermaid, a dashed one in dot. topo looks for Service
names in the `env[].value` and `args` of every container and init container. A name counts when
it appears as a whole host: `name`, `name.ns`, `name.ns.svc` or `name.ns.svc.cluster.local`, at
the start or after `//`, `@`, `=`, a comma, a quote or a space, and followed by `:port`, `/`, a
comma, a quote, a space or the end. A bare `name` only matches a Service in the workload's own
namespace. A URL scheme (`redis://`) or path (`/api/`) is not a host, and a workload naming a
Service that selects its own pods (`OTEL_SERVICE_NAME=api`) is not calling anything.

The shop's api gets its three calls from these env values:

```yaml
env:
  - name: DB_HOST
    value: postgres
  - name: CACHE_URL
    value: redis://redis:6379
  - name: PAY_URL
    value: https://payments
```

The **bare-name rule** guards against the commonest false positive. An env value that is only a
Service name, with nothing around it, is a call only when the variable's name contains `HOST`,
`ADDR`, `URL`, `URI`, `ENDPOINT`, `SERVER`, `BROKER` or `BOOTSTRAP`. `DB_HOST=postgres` is a call.
`POSTGRES_DB=kates` names a database, and is not a call even when a Service `kates` exists. The
rule applies to env values only: an arg that is exactly a Service name counts.

Calls cannot see addresses in ConfigMaps or Secrets (never read), in a container's `command`, in
`valueFrom` env, in files inside the image, or found at runtime. If the guesses do more harm than
good, `inferCalls: false` turns them off.

### Roles

Each workload gets the first role that fits:

1. `database`, `cache` or `queue` when the main container's image matches that role's
   `rolePatterns`. A pattern is a regular expression matched anywhere in the image's registry and
   repository, never its tag, so a tag like `3.6-kafka-4.3` does not make an image a queue.
2. `frontend` when it is exposed and its image matches the `frontend` patterns (nginx, httpd,
   envoy, traefik and haproxy by default).
3. `entrypoint` when it is exposed: a Service selecting it is a LoadBalancer or NodePort, or an
   Ingress in the same namespace routes to that Service.
4. `job` for CronJobs and Jobs.
5. `worker` when no Service selects it.
6. `backend` otherwise.

An ExternalName Service, whose selector Kubernetes ignores, and a Service without a selector
(manual Endpoints) are `external`. Other Services,
Ingresses and HPAs have no role. ConfigMaps and Secrets are `config`, PVCs `storage`.

Two consequences. Roles from images only work for images with telling names: an in-house
`ghcr.io/acme/db` is not a `database` until you add it to `rolePatterns`, and anything with `redis` in
its registry or repository is a `cache`, a Redis exporter included. And `worker` means "no Service
selects it", not "consumes a queue": a queue consumer with a metrics Service is a `backend`.

### Patterns

The pattern comes from the app's workload roles and calls. The first rule that matches wins:

| Pattern | Rule |
| --- | --- |
| `monolith` | exactly one workload |
| `event-driven` | at least one `queue` and one `worker` |
| `microservices` | 4 or more `backend` or `entrypoint` workloads, and 3 or more `calls` edges between them (each from one of them to a Service of the app that selects another) |
| `n-tier` | an `entrypoint` or `frontend`, and a `database` |
| `custom` | anything else, including an app with no workloads |

The shop is `event-driven` although it also has a frontend and a database. A pattern is a short
label for scanning a list of apps and for noticing in a compare that an app changed shape. It is
not a verdict on the design. `microservices` depends on inferred calls, so with
`inferCalls: false` no app gets it.

### Snapshots and compare

`kubectl topo snapshot > prod.json` writes the model as JSON, whatever `-o` says. `compare A B`
reads each side as a snapshot file when that file exists, else as a kube context name
([details](../README.md#compare)). It records a gap for every difference:

| Scope | Compared | Breaks iso |
| --- | --- | --- |
| `cluster` | Kubernetes version, node count, node architectures | no |
| `app` | apps present on one side only | yes |
| `pattern` | each app's pattern | yes |
| `component` | components present on one side only | yes |
| `image` | each component's images | yes |
| `role`, `exposure` | each component's role and exposure | yes |
| `replicas` | each workload's replicas | yes |
| `edge` | edges present on one side only | yes |

Apps match by namespace and name. With `--match-by-name` they match by name alone, so app `shop`
in namespace `shop-prod` pairs with `shop` in `shop-staging`; a name used by more than one app on
either side still matches by namespace, and if each side has exactly one `ns:<namespace>` app the
other lacks, those two pair. Components match by kind and name, and edges by type and by the
kinds and names at both ends, namespaces left out. Images are normalized first (`nginx`, `nginx:latest` and
`docker.io/library/nginx:latest` are equal, and an image with a digest compares by digest), then
compared as an ordered list, so swapping two containers is a gap.

Replicas are skipped for a workload an HPA scales on either side, because the HPA writes them; the
HPA and its `scales` edge are compared instead. DaemonSets, CronJobs and Jobs have no replica
count, since a DaemonSet's follows the node count. Replicas are the count the spec asks for,
except for operator-owned components, where they are the pod count when the snapshot was taken.

A gap matching a `compare.accept` entry (a glob over its path, an optional scope and a required
reason) moves from `gaps` to `accepted` and does not break iso, whatever its scope.

Ports, the namespace list, the context name, each node's name, role, OS, kubelet version and
Ready state, the namespaces of components and edges, and warnings are not compared, nor is
anything outside the model.

The exit code is `0` when iso, `1` when not, `2` on error, so a CI job can fail on drift.
[Example 5](examples.md#5-is-staging-the-same-as-prod) compares prod with a deliberately drifted
staging and explains each gap.

## What topo does not do

- It does not change the cluster: no writes, no annotations, no agent, no CRDs to install.
- It does not observe traffic. Every edge comes from object specs, none from connections, flow
  logs or a service mesh.
- It does not report health. Replicas are what the spec asks for (for an operator-owned
  component, its unfinished pods), not how many pods are ready. Node `Ready` is the only status
  it shows.
- It does not compare configuration. Env values, resource requests and limits, probes, security
  contexts, labels, annotations and ConfigMap or Secret contents are outside the model, and ports
  are recorded but compared only with `compare.ports`. Two iso clusters can still behave differently; pair topo with a
  manifest diff when configuration matters.
- It reads few custom resources: Gateway API HTTPRoutes and GRPCRoutes (v1) and Argo Rollouts,
  each only where its CRD is installed. OpenShift Routes, service mesh resources and Gateways
  themselves are invisible, and an operator's resource is seen only through the pods it owns.
  Exposure comes from Ingresses (`ingress`), Gateway API routes (`gateway`), and LoadBalancer and
  NodePort Services.

## Known limits

These are known and deliberate. Most are marked with a `shortcut:` comment in the code.

- **Bare pods are skipped.** A pod with no controller is not a workload and does not appear.
- **A Rollout using `workloadRef` has no template.** A Rollout that points at a Deployment's pod
  template instead of holding its own shows no images and gets no `selects` edges; the
  Deployment it references still shows on its own.
- **Per-run pods show up.** Running pods of an Argo Workflow or a Tekton TaskRun count as
  operator-owned components, and come and go between snapshots. `compare.ignoreKinds` hides them
  from compare.
- **Standalone Jobs stay.** A Job not created by a CronJob is listed whatever its status, so a
  finished migration Job left on one cluster is a component gap. Add `Job` to
  `compare.ignoreKinds` if that is noise.
- **Operator components are read from one pod.** That pod's admission-injected volumes (such as
  `kube-root-ca.crt`) and sidecars show up, the other pods' per-pod PVCs do not, and a Service
  selecting a per-pod label (`strimzi.io/pod-name`) gets no `selects` edge.
- **Gateway API v1 only.** Clusters still serving routes only as `v1beta1` (Gateway API before
  1.0) show none.
- **NetworkPolicy peers outside the workloads are not drawn.** `ipBlock` peers and rules with no
  peers give no `allows` edge. With `-n NS` only that namespace is read, so a `namespaceSelector`
  peer elsewhere gives none either. `policyTypes` is not read: rules apply as written.
- **The host-variable check is a substring match.** `SECURITY_LEVEL` contains `URI`, so a bare
  Service name in it counts as a call.
