# preview-env-operator

A Kubernetes operator that spins up short-lived **preview environments** for a
branch or pull request, and tears them down again when they expire.

> Work in progress. I'm building this to learn how controllers and operators
> work under the hood — expect things to move around.

## Idea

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

The operator should turn that into an isolated namespace with a Deployment,
Service and Ingress, copy in the shared secrets the app needs, and delete the
whole thing once the TTL runs out.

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
- [ ] Helm chart
