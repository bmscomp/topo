# Worked examples

Seven tasks, each with its goal, the commands, the real output and how to read it. For why
kubectl-topo exists, see [overview.md](overview.md); for habits that make it useful day to day,
see [guide.md](guide.md); for every command, flag and config key, see the [README](../README.md).

The output below comes from kubectl topo v0.1.1. A `$` line is the command. A `[exit N]` line is
not printed by topo: it records a non-zero exit code.

## The setup

Two kind clusters, with their contexts renamed to `prod` and `staging`:

```sh
kind create cluster --name topo-docs-prod
kind create cluster --name topo-docs-staging
kubectl config rename-context kind-topo-docs-prod prod
kubectl config rename-context kind-topo-docs-staging staging
kubectl config use-context prod
```

prod runs the sample `shop` app and one unlabeled Deployment:

```sh
kubectl --context prod apply -f testdata/shop.yaml -f testdata/unlabeled.yaml
```

`testdata/unlabeled.yaml` creates namespace `misc` with a busybox Deployment, `lonely`, that has no
app labels. It also adds a Deployment to `kube-system`, which topo hides by default.

staging runs `staging.yaml`, which you make from a copy of `testdata/shop.yaml` with four changes:

1. Deployment `api`: image `ghcr.io/acme/api:2.1` becomes `ghcr.io/acme/api:2.2`.
2. Deployment `worker`: `replicas: 3` becomes `replicas: 1`.
3. CronJob `report` is removed.
4. A staging-only ConfigMap, `feature-flags`, is appended to the file, and the `api` container
   reads it through a third `envFrom` entry:

```yaml
          envFrom:
            - configMapRef:
                name: api-config
            - secretRef:
                name: api-db
            - configMapRef:
                name: feature-flags
```

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: feature-flags
  namespace: shop
  labels:
    app.kubernetes.io/part-of: shop
data:
  NEW_CHECKOUT: "true"
```

```sh
kubectl --context staging apply -f staging.yaml
```

staging does not get `unlabeled.yaml`. Both clusters have one node, with the same Kubernetes
version and architecture. Commands without `--context` run against `prod`, the current context.
The examples run in order, and three of them change the clusters: example 4 labels `lonely` in
prod, example 5 moves staging's app to another namespace, and example 6 edits prod by hand.

## 1. What is running on this cluster?

Goal: a first map of a cluster you do not know.

```text
$ kubectl topo cluster
CONTEXT:   prod
VERSION:   v1.37.0

NODE                           ROLE            ARCH    OS      KUBELET   STATUS
topo-docs-prod-control-plane   control-plane   arm64   linux   v1.37.0   Ready

NAMESPACE            APPS
default              0
kube-node-lease      0
kube-public          0
kube-system          0
local-path-storage   1
misc                 1
shop                 1
```

```text
$ kubectl topo apps -A
NAMESPACE            NAME                    PATTERN        COMPONENTS   ENTRYPOINTS   IMAGES
local-path-storage   ns:local-path-storage   monolith       2            -             docker.io/kindest/local-path-provisioner:v20260820-69b56db7
misc                 ns:misc                 monolith       1            -             docker.io/library/busybox:1.36
shop                 shop                    event-driven   18           frontend      docker.io/library/nginx:1.27,docker.io/library/postgres:16,docker.io/library/rabbitmq:3,docker.io/library/redis:7,ghcr.io/acme/api:2.1,ghcr.io/acme/report:2.1,ghcr.io/acme/worker:2.1
```

`cluster` lists the nodes, then each namespace with the number of apps found in it. The `kube-*`
namespaces are excluded by default, so they count 0 apps whatever runs in them; `-n kube-system`
shows that namespace anyway. `apps` has one
row per app (`-A` is the default). `shop` is named after its `app.kubernetes.io/part-of` label; the
other two carry no grouping label, so they are named after their namespace: kind's storage
provisioner and the `lonely` Deployment. Images are normalized, so `nginx:1.27` in the manifest
shows as `docker.io/library/nginx:1.27`.

A wrong app name prints the names that exist. Without `-n`, `app` looks in every namespace:

```text
$ kubectl topo app nosuch
Error: app "nosuch" not found; available: ns:local-path-storage, ns:misc, shop
[exit 2]
```

## 2. What does the shop app look like, and how do its parts talk?

Goal: the components of one app, their roles, and the interactions between them.

```text
$ kubectl topo app shop -n shop
APP:       shop/shop
PATTERN:   event-driven

KIND                      NAME         ROLE       IMAGES                          REPLICAS   EXPOSURE
ConfigMap                 api-config   config     -                               -          -
CronJob                   report       job        ghcr.io/acme/report:2.1         -          -
Deployment                api          backend    ghcr.io/acme/api:2.1            2          -
Deployment                frontend     frontend   docker.io/library/nginx:1.27    2          ingress
Deployment                redis        cache      docker.io/library/redis:7       1          -
Deployment                worker       worker     ghcr.io/acme/worker:2.1         3          -
HorizontalPodAutoscaler   api          -          -                               -          -
Ingress                   web          -          -                               -          -
PersistentVolumeClaim     data         storage    -                               -          -
Secret                    api-db       config     -                               -          -
Service                   api          -          -                               -          -
Service                   frontend     -          -                               -          ingress
Service                   payments     external   -                               -          -
Service                   postgres     -          -                               -          -
Service                   rabbitmq     -          -                               -          -
Service                   redis        -          -                               -          -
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

Each component gets a role. `postgres`, `redis` and `rabbitmq` get theirs from their image names;
`frontend` is nginx exposed by the Ingress; `worker` is a worker because no Service selects it;
`api` is a backend (a Service selects it, nothing exposes it); `payments` is `external` because it
is an ExternalName Service. The ConfigMap, Secret and PVC appear because
the workloads reference them (topo never reads Secrets, only their names). The pattern is
`event-driven` because the app has a queue and a worker. The rules are in
[Roles](overview.md#roles) and [Patterns](overview.md#patterns).

`selects`, `routes`, `mounts` and `scales` are read from the specs. `calls (inferred)` is a guess
from Service names in container env values and args. Here they come from `DB_HOST=postgres`,
`CACHE_URL=redis://redis:6379` and `PAY_URL=https://payments` in `api`, and
`AMQP=amqp://rabbitmq:5672` in `worker`.

The tree puts each interaction under the component it starts from, which answers "what does `api`
depend on" at a glance:

```text
$ kubectl topo app shop -n shop -o tree
shop/shop (event-driven)
├── ConfigMap/api-config (config)
├── CronJob/report (job) ghcr.io/acme/report:2.1
├── Deployment/api (backend) ghcr.io/acme/api:2.1
│   ├── mounts → ConfigMap/api-config
│   ├── mounts → Secret/api-db
│   ├── calls (inferred) → Service/payments
│   ├── calls (inferred) → Service/postgres
│   └── calls (inferred) → Service/redis
├── Deployment/frontend (frontend) docker.io/library/nginx:1.27
├── Deployment/redis (cache) docker.io/library/redis:7
├── Deployment/worker (worker) ghcr.io/acme/worker:2.1
│   └── calls (inferred) → Service/rabbitmq
├── HorizontalPodAutoscaler/api
│   └── scales → Deployment/api
├── Ingress/web
│   └── routes → Service/frontend
├── PersistentVolumeClaim/data (storage)
├── Secret/api-db (config)
├── Service/api
│   └── selects → Deployment/api
├── Service/frontend
│   └── selects → Deployment/frontend
├── Service/payments (external)
├── Service/postgres
│   └── selects → StatefulSet/postgres
├── Service/rabbitmq
│   └── selects → StatefulSet/rabbitmq
├── Service/redis
│   └── selects → Deployment/redis
├── StatefulSet/postgres (database) docker.io/library/postgres:16
│   └── mounts → PersistentVolumeClaim/data
└── StatefulSet/rabbitmq (queue) docker.io/library/rabbitmq:3
```

To list only the guesses, filter the JSON. There, keys carry the namespace (`Kind/namespace/name`):

```text
$ kubectl topo app shop -n shop -o json | jq -c '.edges[] | select(.inferred)'
{"from":"Deployment/shop/api","to":"Service/shop/payments","type":"calls","inferred":true}
{"from":"Deployment/shop/api","to":"Service/shop/postgres","type":"calls","inferred":true}
{"from":"Deployment/shop/api","to":"Service/shop/redis","type":"calls","inferred":true}
{"from":"Deployment/shop/worker","to":"Service/shop/rabbitmq","type":"calls","inferred":true}
```

## 3. Draw it

Goal: a diagram of the app for a design doc or a pull request.

```sh
kubectl topo app shop -n shop -o mermaid
```

The output of the current version (newer than the v0.1.1 used for the other examples), unchanged,
in a `mermaid` block (GitHub draws it):

```mermaid
%%{init: {"flowchart": {"curve": "linear", "wrappingWidth": 400}, "themeVariables": {"edgeLabelBackground": "#ffffff"}}}%%
graph LR
  Deployment_2fshop_2fapi("<b>api</b><br/><small>Deployment · backend</small><br/><small>ghcr.io/acme/api:2.1</small>"):::backend
  ConfigMap_2fshop_2fapi_2dconfig[/"<b>api-config</b><br/><small>ConfigMap · config</small>"/]:::config
  Secret_2fshop_2fapi_2ddb[/"<b>api-db</b><br/><small>Secret · config</small>"/]:::config
  Service_2fshop_2fpayments(["<b>payments</b><br/><small>Service · external</small>"]):::external
  Service_2fshop_2fpostgres["<b>postgres</b><br/><small>Service</small>"]:::plain
  Service_2fshop_2fredis["<b>redis</b><br/><small>Service</small>"]:::plain
  HorizontalPodAutoscaler_2fshop_2fapi["<b>api</b><br/><small>HPA</small>"]:::plain
  Service_2fshop_2fapi["<b>api</b><br/><small>Service</small>"]:::plain
  StatefulSet_2fshop_2fpostgres[("<b>postgres</b><br/><small>StatefulSet · database</small><br/><small>docker.io/library/postgres:16</small>")]:::database
  Deployment_2fshop_2fredis[("<b>redis</b><br/><small>Deployment · cache</small><br/><small>docker.io/library/redis:7</small>")]:::cache
  PersistentVolumeClaim_2fshop_2fdata[("<b>data</b><br/><small>PVC · storage</small>")]:::storage
  Deployment_2fshop_2fworker("<b>worker</b><br/><small>Deployment · worker</small><br/><small>ghcr.io/acme/worker:2.1</small>"):::worker
  Service_2fshop_2frabbitmq["<b>rabbitmq</b><br/><small>Service</small>"]:::plain
  StatefulSet_2fshop_2frabbitmq>"<b>rabbitmq</b><br/><small>StatefulSet · queue</small><br/><small>docker.io/library/rabbitmq:3</small>"]:::queue
  Ingress_2fshop_2fweb["<b>web</b><br/><small>Ingress</small>"]:::plain
  Service_2fshop_2ffrontend["<b>frontend</b><br/><small>Service</small>"]:::plain
  Deployment_2fshop_2ffrontend("<b>frontend</b><br/><small>Deployment · frontend</small><br/><small>docker.io/library/nginx:1.27</small>"):::frontend
  CronJob_2fshop_2freport[["<b>report</b><br/><small>CronJob · job</small><br/><small>ghcr.io/acme/report:2.1</small>"]]:::job
  Deployment_2fshop_2fapi -->|mounts| ConfigMap_2fshop_2fapi_2dconfig
  Deployment_2fshop_2fapi -->|mounts| Secret_2fshop_2fapi_2ddb
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fpayments
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fpostgres
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fredis
  HorizontalPodAutoscaler_2fshop_2fapi -->|scales| Deployment_2fshop_2fapi
  Service_2fshop_2fapi -->|selects| Deployment_2fshop_2fapi
  Service_2fshop_2fpostgres -->|selects| StatefulSet_2fshop_2fpostgres
  Service_2fshop_2fredis -->|selects| Deployment_2fshop_2fredis
  StatefulSet_2fshop_2fpostgres -->|mounts| PersistentVolumeClaim_2fshop_2fdata
  Deployment_2fshop_2fworker -.->|calls| Service_2fshop_2frabbitmq
  Service_2fshop_2frabbitmq -->|selects| StatefulSet_2fshop_2frabbitmq
  Ingress_2fshop_2fweb -->|routes| Service_2fshop_2ffrontend
  Service_2fshop_2ffrontend -->|selects| Deployment_2fshop_2ffrontend
  linkStyle 12 stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99
  linkStyle 6,7,8,11,13 stroke:#7b8794,color:#52606d
  linkStyle 2,3,4,10 stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99
  linkStyle 0,1,9 stroke:#b8ad73,color:#6e6330
  linkStyle 5 stroke:#9a6a24,color:#7a5418
  classDef entrypoint fill:#dbe7f5,stroke:#3d6a99,color:#1f2933
  classDef frontend fill:#dbe7f5,stroke:#3d6a99,color:#1f2933
  classDef backend fill:#dcefe4,stroke:#3b7a57,color:#1f2933
  classDef worker fill:#f8ead6,stroke:#9a6a24,color:#1f2933
  classDef job fill:#f8ead6,stroke:#9a6a24,color:#1f2933
  classDef database fill:#e6e0f2,stroke:#5e4b8b,color:#1f2933
  classDef cache fill:#f6dfe6,stroke:#94455e,color:#1f2933
  classDef storage fill:#e9e9e9,stroke:#6b6b6b,color:#1f2933
  classDef queue fill:#d9eeee,stroke:#2f7373,color:#1f2933
  classDef config fill:#fbf6dc,stroke:#8f8240,color:#1f2933
  classDef external fill:#ffffff,stroke:#7b8794,stroke-dasharray:5 3,color:#52606d
  classDef plain fill:#ffffff,stroke:#a3adb8,color:#52606d
```

Shapes say what a component is: databases, caches and volumes are cylinders, queues are flags,
ConfigMaps and Secrets are slanted, external Services are dashed pills, and plain white boxes are
Services, Ingresses and autoscalers. Solid arrows are read from the specs; dotted arrows are
inferred calls, and request edges (`routes`, `calls`) are blue. Node ids are built from
`Kind/namespace/name`. `kubectl topo apps -o mermaid` draws every app, each in its own subgraph.

## 4. Workloads named `ns:<namespace>`, and how to group them

Goal: understand an app topo named after its namespace, then name it, hide what is not an app, or
cut apps differently.

```text
$ kubectl topo app ns:misc -n misc
APP:       misc/ns:misc
PATTERN:   monolith

KIND         NAME     ROLE     IMAGES                           REPLICAS   EXPOSURE
Deployment   lonely   worker   docker.io/library/busybox:1.36   1          -
```

`lonely` carries none of the `groupBy` keys, so it lands in app `ns:misc` instead of being dropped.
It is a `worker` because no Service selects it, and one workload makes a `monolith`.

To hide kind's storage provisioner, exclude its namespace in a config file:

```text
$ cat config.yaml && kubectl topo --config config.yaml apps -A
# kind's storage provisioner is cluster plumbing, not an app: hide it.
# Lists replace the default list, so the three defaults are repeated.
excludeNamespaces:
  - kube-system
  - kube-public
  - kube-node-lease
  - local-path-storage
NAMESPACE   NAME      PATTERN        COMPONENTS   ENTRYPOINTS   IMAGES
misc        ns:misc   monolith       1            -             docker.io/library/busybox:1.36
shop        shop      event-driven   18           frontend      docker.io/library/nginx:1.27,docker.io/library/postgres:16,docker.io/library/rabbitmq:3,docker.io/library/redis:7,ghcr.io/acme/api:2.1,ghcr.io/acme/report:2.1,ghcr.io/acme/worker:2.1
```

To give `lonely` a real app name, label it with the first `groupBy` key:

```text
$ kubectl label deployment lonely -n misc app.kubernetes.io/part-of=toolbox && kubectl topo apps -n misc
deployment.apps/lonely labeled
NAMESPACE   NAME      PATTERN    COMPONENTS   ENTRYPOINTS   IMAGES
misc        toolbox   monolith   1            -             docker.io/library/busybox:1.36
```

`groupBy` also decides how apps are cut. With `app.kubernetes.io/name` first, each component of
`shop` becomes its own app:

```text
$ cat config-split.yaml && kubectl topo --config config-split.yaml apps -n shop
# Name apps after each component first, then the product they are part of.
groupBy:
  - app.kubernetes.io/name
  - app.kubernetes.io/part-of
NAMESPACE   NAME       PATTERN    COMPONENTS   ENTRYPOINTS   IMAGES
shop        api        monolith   5            -             ghcr.io/acme/api:2.1
shop        frontend   monolith   3            frontend      docker.io/library/nginx:1.27
shop        postgres   monolith   3            -             docker.io/library/postgres:16
shop        rabbitmq   monolith   2            -             docker.io/library/rabbitmq:3
shop        redis      monolith   2            -             docker.io/library/redis:7
shop        report     monolith   1            -             ghcr.io/acme/report:2.1
shop        shop       custom     1            -             -
shop        worker     monolith   1            -             ghcr.io/acme/worker:2.1
```

Each workload takes its Services, Ingress, HPA, ConfigMap, Secret and PVC with it, so `api` has 5
components. The ExternalName Service `payments` selects no workload, so it is grouped by its own
labels: it only has `part-of: shop`, and becomes app `shop`, whose pattern is `custom` because it
has no workload. All keys are in [Configuration](../README.md#configuration).

## 5. Is staging the same as prod?

Goal: every difference between two clusters, and whether they are iso.

```text
$ kubectl topo compare prod staging
SCOPE       PATH                                                      KIND           A                      B
app         misc/toolbox                                              missing_in_b   -                      -
component   shop/shop/ConfigMap/feature-flags                         missing_in_a   -                      -
component   shop/shop/CronJob/report                                  missing_in_b   -                      -
image       shop/shop/Deployment/api                                  changed        ghcr.io/acme/api:2.1   ghcr.io/acme/api:2.2
replicas    shop/shop/Deployment/worker                               changed        3                      1
edge        shop/shop/Deployment/api→ConfigMap/feature-flags mounts   missing_in_a   -                      -

ISO: no
[exit 1]
```

A path is `namespace/app/Kind/name` (only `namespace/app` for an app gap). A side is a kube context
name or a snapshot file. The six gaps map to the setup:

- `app misc/toolbox missing_in_b`: `unlabeled.yaml` was applied to prod only.
- `component ConfigMap/feature-flags missing_in_a`: staging's `api` references it. topo does not
  list ConfigMaps; it sees them through the pod templates that use them.
- `edge ... mounts missing_in_a`: the same change, as an interaction.
- `component CronJob/report missing_in_b`: removed in staging.
- `image` and `replicas`: the new `api` tag and the scaled-down `worker`.

`api` shows no replicas gap: an HPA scales it, and topo does not compare the replicas of a
workload an HPA scales. There is no `cluster` gap because both clusters have the same version,
node count and architecture; cluster gaps are shown but do not break iso.

To compare one namespace only, pass `-n`. The `misc/toolbox` gap goes away:

```text
$ kubectl topo compare prod staging -n shop
SCOPE       PATH                                                      KIND           A                      B
component   shop/shop/ConfigMap/feature-flags                         missing_in_a   -                      -
component   shop/shop/CronJob/report                                  missing_in_b   -                      -
image       shop/shop/Deployment/api                                  changed        ghcr.io/acme/api:2.1   ghcr.io/acme/api:2.2
replicas    shop/shop/Deployment/worker                               changed        3                      1
edge        shop/shop/Deployment/api→ConfigMap/feature-flags mounts   missing_in_a   -                      -

ISO: no
[exit 1]
```

Staging often runs other tags and fewer replicas on purpose. Two flags drop those gaps:

```text
$ kubectl topo compare prod staging --ignore-tags --ignore-replicas
SCOPE       PATH                                                      KIND           A   B
app         misc/toolbox                                              missing_in_b   -   -
component   shop/shop/ConfigMap/feature-flags                         missing_in_a   -   -
component   shop/shop/CronJob/report                                  missing_in_b   -   -
edge        shop/shop/Deployment/api→ConfigMap/feature-flags mounts   missing_in_a   -   -

ISO: no
[exit 1]
```

`--ignore-tags` compares `ghcr.io/acme/api` by repository only, and `--ignore-replicas` drops the
`worker` gap. The four gaps left are structural, so the exit code is still 1. The flags are in
[Compare](../README.md#compare).

For a count per scope, use JSON:

```text
$ kubectl topo compare prod staging -o json | jq '{iso, summary}'
{
  "iso": false,
  "summary": {
    "app": 1,
    "component": 2,
    "edge": 1,
    "image": 1,
    "replicas": 1
  }
}
```

### When staging uses another namespace

Apps are matched by `namespace/app`. After the runs above, staging's app was moved to namespace
`shop-staging` (namespace `shop` deleted, the manifest reapplied with the namespace renamed). prod
is read from `prod.json`, the snapshot made in example 6, which holds the same prod as above
(make it first with `kubectl topo --context prod snapshot > prod.json`):

```text
$ kubectl topo compare prod.json staging
SCOPE   PATH                KIND           A   B
app     misc/toolbox        missing_in_b   -   -
app     shop-staging/shop   missing_in_a   -   -
app     shop/shop           missing_in_b   -   -

ISO: no
[exit 1]
```

The same app in two namespaces is two app gaps, and the real differences are hidden.
`--match-by-name` pairs apps by name, and paths lose their namespace:

```text
$ kubectl topo compare prod.json staging --match-by-name
SCOPE       PATH                                                 KIND           A                      B
component   shop/ConfigMap/feature-flags                         missing_in_a   -                      -
component   shop/CronJob/report                                  missing_in_b   -                      -
image       shop/Deployment/api                                  changed        ghcr.io/acme/api:2.1   ghcr.io/acme/api:2.2
replicas    shop/Deployment/worker                               changed        3                      1
edge        shop/Deployment/api→ConfigMap/feature-flags mounts   missing_in_a   -                      -
app         toolbox                                              missing_in_b   -                      -

ISO: no
[exit 1]
```

## 6. What changed since the last release?

Goal: save prod's topology at release time, then see what has drifted since.

```text
$ kubectl topo --context prod snapshot > prod.json
$ head -30 prod.json
{
  "cluster": {
    "context": "prod",
    "version": "v1.37.0",
    "nodes": [
      {
        "name": "topo-docs-prod-control-plane",
        "role": "control-plane",
        "arch": "arm64",
        "os": "linux",
        "kubeletVersion": "v1.37.0",
        "ready": true
      }
    ],
    "namespaces": [
      "default",
      "kube-node-lease",
      "kube-public",
      "kube-system",
      "local-path-storage",
      "misc",
      "shop"
    ]
  },
  "apps": [
    {
      "name": "ns:local-path-storage",
      "namespace": "local-path-storage",
      "pattern": "monolith",
      "components": [
```

`snapshot` always writes JSON: the cluster, then every app. Compared right away with the live
cluster, it is iso (exit 0):

```text
$ kubectl topo compare prod.json prod
SCOPE   PATH   KIND   A   B

ISO: yes
```

Later, someone changes prod by hand:

```text
$ kubectl set image deployment/redis -n shop redis=redis:7.4 && kubectl scale deployment/frontend -n shop --replicas=3
deployment.apps/redis image updated
deployment.apps/frontend scaled
```

```text
$ kubectl topo compare prod.json prod
SCOPE      PATH                            KIND      A                           B
replicas   shop/shop/Deployment/frontend   changed   2                           3
image      shop/shop/Deployment/redis      changed   docker.io/library/redis:7   docker.io/library/redis:7.4

ISO: no
[exit 1]
```

Side A is the file and side B the live cluster, so the `frontend` row reads "2 replicas at release,
3 now". `-n` cuts a snapshot file to one namespace, as it does a live context. Keep the file with
the release, for example as a CI artifact.

## 7. Stop a deploy when environments drift

Goal: fail a pipeline when staging no longer matches the released prod.

`compare` exits 0 when iso, 1 when not, and 2 on error:

```text
$ kubectl topo compare prod.json staging >/dev/null; echo "exit=$?"
exit=1
```

A gate that tells drift from a broken run:

```sh
rc=0
kubectl topo compare prod.json staging -n shop --ignore-replicas > drift.txt || rc=$?
case $rc in
  0) echo "staging matches prod.json" ;;
  1) echo "staging drifted from prod.json:"; cat drift.txt; exit 1 ;;
  *) echo "kubectl topo failed" >&2; exit 2 ;;
esac
```

`|| rc=$?` keeps the exit code when the shell runs with `set -e`, as CI shells often do; there,
a bare `case $?` is never reached on exit 1 or 2.

Errors go to stderr with exit 2, never 1, so a wrong path or file does not pass as drift:

```text
$ kubectl topo compare prod-old.json prod
Error: prod-old.json: snapshot file does not exist
[exit 2]
$ kubectl topo app shop -n shop -o json > shop-app.json; kubectl topo compare shop-app.json prod
Error: shop-app.json: not a snapshot file: json: unknown field "name"
[exit 2]
```

Write the file `compare` reads with `snapshot`; `app -o json` and `apps -o json` have another shape
and are rejected. A pipe (`compare ... -o json | jq` in example 5 exits 0) or a kind the identity
may not list can still let the gate pass; [Use the exit code in CI](guide.md#use-the-exit-code-in-ci)
covers both traps.
