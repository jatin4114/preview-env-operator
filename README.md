# preview-env-operator

A Kubernetes operator that spins up short-lived **preview environments** for a
branch or pull request, and tears them down again when they expire.

I built it to learn how controllers and operators work under the hood: it
started as a raw client-go controller and grew into a controller-runtime
operator with a CRD, finalizers, TTL cleanup, metrics, an envtest suite and a
Helm chart.

## Install with Helm

```sh
helm install preview-env-operator charts/preview-env-operator \
  --namespace preview-env-operator-system --create-namespace \
  --set ingress.baseDomain=preview.example.com --set ingress.className=nginx
```

The chart installs the CRD, RBAC, the manager Deployment and a metrics Service
(`metrics.serviceMonitor=true` adds a prometheus-operator ServiceMonitor). See
[values.yaml](charts/preview-env-operator/values.yaml) for every option.
`make manifests` keeps the chart's CRD and ClusterRole in step with the code.

## Example

```yaml
apiVersion: preview.jatin4114.github.io/v1alpha1
kind: PreviewEnvironment
metadata:
  name: pr-42
spec:
  image: ghcr.io/example/app:pr-42
  port: 8080
  ttl: 24h
```

The operator turns that into an isolated namespace with a Deployment,
Service and Ingress, copy in the shared secrets the app needs, and delete the
whole thing once the TTL runs out.

## Architecture

```mermaid
flowchart LR
    user([kubectl or CI]) -->|creates| pe[PreviewEnvironment]
    pe --> rec[PreviewEnvironment reconciler]
    rec --> ns[Namespace preview-ns-name]
    rec --> dep[Deployment app]
    rec --> svc[Service app]
    rec --> ing[Ingress name-ns.domain]
    rec -->|phase, conditions, expiresAt| pe
    rec -->|TTL expired: delete| pe
    src[(preview-secrets namespace)] --> sec[Secret sync reconciler]
    sec -->|copies annotated Secrets| ns
    rec -.-> metrics[Prometheus metrics]
```

The manager runs two reconcilers. The PreviewEnvironment reconciler owns the
namespace, Deployment, Service and Ingress for each environment and handles its
TTL. The secret sync reconciler copies Secrets from one source namespace into
opted-in namespaces.

## Design decisions

- **A finalizer instead of owner references for the namespace.** The namespace
  is cluster-scoped and the PreviewEnvironment is namespaced, and Kubernetes
  garbage collection does not follow an owner reference in that direction. The
  namespace records its owner in an annotation, a Namespace watch maps it back
  to the PreviewEnvironment, and a finalizer deletes the namespace before the
  object goes away.
- **CreateOrUpdate with mutate functions.** The reconciler sets only the fields
  it owns on the Deployment and Service, so defaults filled in by the API server
  and changes from other tools are left alone, and an unchanged object is not
  written again.
- **Status on the status subresource.** `Ready`, `Progressing` and `Degraded`
  are computed from the Deployment's rollout state. A status patch is sent only
  when something changed.
- **TTL as a requeue, not a cron.** `expiresAt` is set from the creation time,
  the reconciler requeues for the exact remaining time, and the clock is
  injected so the expiry logic can be tested without waiting.
- **Validation at admission with CEL.** The CRD carries CEL rules
  (`x-kubernetes-validations`), so the API server itself rejects an image with
  whitespace or an env var name that is not a valid identifier. No webhook,
  no certificates to manage, and envtest checks the rules against a real API
  server.
- **Bad input is a terminal error.** An invalid TTL is reported as `Degraded`
  with reason `InvalidSpec` and is not retried with backoff. The CRD also has a
  pattern on `spec.ttl` so most bad values are rejected at admission.
- **Ingress class only when configured.** Setting a class explicitly on every
  Ingress fights clusters that use a default-class admission policy, so the
  operator leaves it unset unless `--ingress-class` is given.
- **Secret sync started on raw client-go.** I wrote it with informers, listers
  and a rate-limited workqueue first, to see what controller-runtime does for
  me, then ported it and deleted the raw version.
  [docs/secret-sync.md](docs/secret-sync.md) has the details.

## What I learned

- **Writing unconditionally is a hot loop.** Every write produces a watch event,
  so a reconciler that always updates re-triggers itself. I hit this twice: the
  secret sync updated its own copies endlessly, and a Deployment restarted on
  every pass because its pod template carried a timestamp that changed each time.
  The fix in both cases was to compare before writing.
- **Ownership has direction.** A cluster-scoped object cannot be garbage
  collected through an owner reference to a namespaced one. Without a finalizer
  the namespaces were left behind with no error anywhere.
- **Cached reads lag behind writes.** A client backed by the informer cache may
  not see an object for a moment after it was created, so tests assert with
  `Eventually` and do not read straight after a write.
- **Envtest namespaces linger.** Deleted namespaces stay in `Terminating` in a
  real API server, so tests generate unique names instead of reusing them.
- **Parse errors need a nil check.** A regular expression match for a TTL like
  `1.5d` returned no groups, and indexing the result panicked. A bad value in a
  spec should become a status condition, never a crash.

## Try the CRD

```sh
make install                                  # apply config/crd
kubectl apply -k config/samples
kubectl get previewenvironments               # or: kubectl get pe
```

The controller creates a namespace `preview-<namespace>-<name>` holding a
Deployment and a Service called `app`, and keeps them in line with the spec:
changing the image, port or env rolls out a new version. Deleting the
PreviewEnvironment deletes that namespace (a finalizer holds the object until
the namespace is gone).

`spec.ttl` (a Go duration such as `24h`, or whole days or weeks such as `3d`
or `2w`) counts from creation. The expiry
time shows in `status.expiresAt` and the `EXPIRES` column; once it passes, the
operator sets the phase to `Expired` and deletes the PreviewEnvironment, which
takes its namespace with it. Without a TTL an environment lives until deleted.

Each environment also gets an Ingress for `<name>-<namespace>.<base domain>`:

| Flag | Default | Meaning |
|---|---|---|
| `--ingress-base-domain` | `localtest.me` | Domain environments are served under. Empty turns Ingress off. |
| `--ingress-class` | cluster default | IngressClass to use, e.g. `nginx`. |

`*.localtest.me` resolves to `127.0.0.1`, so on a local kind cluster with an
ingress controller `http://pr-42-default.localtest.me` works without any DNS
setup.

Progress is reported on the object's status:

```sh
kubectl get pe pr-42
# NAME    IMAGE                       PHASE   AGE   EXPIRES
# pr-42   ghcr.io/example/app:pr-42   Ready   2m
kubectl get pe pr-42 -o jsonpath='{.status.conditions}'
```

`Ready` is true once the Deployment is fully rolled out, `Progressing` while a
rollout is under way, and `Degraded` when reconciling fails or the rollout has
stalled (for example on an image that cannot be pulled). `status.url` holds the
Ingress URL, or the app's in-cluster address when Ingress is turned off.

## Metrics

The manager serves Prometheus metrics on `:8080/metrics`. Besides the standard
controller-runtime ones:

| Metric | Type | Meaning |
|---|---|---|
| `preview_environments{phase}` | gauge | Environments that exist now, by phase. |
| `preview_environments_expired_total` | counter | Environments deleted because their TTL ran out. |

## Secret sync

Preview apps usually need the same few credentials (a registry pull secret, a
shared API key). Annotate a Secret in the source namespace
(`--secret-source-namespace`, default `preview-secrets`):

```sh
kubectl -n preview-secrets annotate secret regcred preview.jatin4114.github.io/sync=true
```

and opt a namespace in to receive it:

```sh
kubectl label namespace pr-42 preview.jatin4114.github.io/inject-secrets=true
```

Copies are labelled `preview.jatin4114.github.io/synced-from`. A Secret that
already exists without that label is never overwritten. Hand edits to a copy
are reverted, and `preview.jatin4114.github.io/synced-at` shows when its data was
last written. Copies are deleted when the source is deleted or loses its
annotation, or when the namespace opts out.

This started as a plain client-go controller (informers, listers, workqueue)
and now runs on controller-runtime; [docs/secret-sync.md](docs/secret-sync.md)
covers what changed in the port.

## Run it on kind

With docker, kind, kubectl and helm installed and port 80 free:

```sh
KEEP_CLUSTER=1 make test-e2e
```

This creates a cluster, installs Traefik as the ingress controller, deploys
the operator, applies the sample and curls its preview URL. Without
`KEEP_CLUSTER=1` the cluster is deleted afterwards.

## Images

Pushing a `v*` tag builds the manager for `linux/amd64` and `linux/arm64` and
publishes it to `ghcr.io/jatin4114/preview-env-operator`, tagged with the
version. `make docker-build` builds a local image for the current machine.

## Tests

```sh
make test
```

runs the unit tests and an [envtest](https://book.kubebuilder.io/reference/envtest)
suite that starts a real kube-apiserver and etcd with the CRD installed and
runs the reconciler against them. `setup-envtest` downloads those binaries into
`bin/` (Linux, macOS and Windows builds exist). A plain `go test ./...` without
`KUBEBUILDER_ASSETS` skips the envtest cases.

## Status

- [x] Project skeleton (controller-runtime manager, health probes, Makefile, Dockerfile)
- [x] `PreviewEnvironment` CRD (v1alpha1)
- [x] Reconcile Namespace / Deployment / Service / Ingress
- [x] Status: phase, URL and Ready / Progressing / Degraded conditions
- [x] RBAC generated from markers
- [x] TTL based cleanup
- [x] Secret sync into opted-in namespaces (ported from client-go to controller-runtime)
- [x] envtest suite against a real API server
- [x] GitHub Actions CI: lint, envtest suite, generated-file check, build
- [x] Multi-arch image published to GHCR on tags
- [x] End-to-end test on kind, from sample to preview URL
- [x] Metrics for existing and expired environments
- [x] Helm chart
- [x] CEL validation rules on the spec

CI (lint, envtest suite, generated-file check, Helm lint, build and the kind
end-to-end test) is green on main: [latest verified run](https://github.com/jatin4114/preview-env-operator/actions/runs/51461851117). The v0.2.0
multi-arch image was published by [this release run](https://github.com/jatin4114/preview-env-operator/actions/runs/51458007486).
