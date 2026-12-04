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
are reverted, and `preview.jatin4114.github.io/synced-at` shows when it was last
synced.

## Status

- [x] Project skeleton (controller-runtime manager, health probes, Makefile, Dockerfile)
- [ ] `PreviewEnvironment` CRD
- [ ] Reconcile Namespace / Deployment / Service
- [ ] Ingress + TTL based cleanup
- [ ] Secret sync into preview namespaces
- [ ] Tests, CI, Helm chart
