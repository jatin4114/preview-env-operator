# Secret sync: from client-go to controller-runtime

Secret sync was first written directly against client-go, the way controllers
were built before controller-runtime: a shared informer factory for Secrets
and Namespaces, listers on top of its cache, a rate-limited workqueue of Secret
names and a worker goroutine draining it. It ran inside the manager as a plain
`Runnable`. It now runs as a second reconciler on the same manager.

## What stayed the same

- **The key.** A request is still the name of a Secret in the source
  namespace. A source and all of its copies share that name, so one reconcile
  sees the whole picture and can create, update and prune in a single pass.
- **Level-based sync.** Reconcile never looks at what changed. It reads the
  source and the opted-in namespaces and makes the copies match.
- **Safety rules.** A Secret without the `synced-from` label is never
  overwritten, unchanged copies are not written (a write would cause an event
  that brings the reconcile straight back), and deletes carry a UID
  precondition.

## What changed

| client-go version | controller-runtime version |
|---|---|
| Own `SharedInformerFactory`, started and synced by hand | Manager's shared cache, also used by the PreviewEnvironment reconciler |
| Listers for reads, clientset for writes | One `client.Client`: reads from the cache, writes to the API server |
| Event handlers that filter and enqueue | `Watches` + `EnqueueRequestsFromMapFunc` for Secrets, a predicate on the opt-in label for Namespaces |
| `ResourceVersion` check to drop relist replays | Dropped: the cache's periodic resync (10 hours by default) costs one reconcile per shared Secret that writes nothing |
| Worker loop, `Forget` / `AddRateLimited` / `Done` | Returning an error from `Reconcile` |
| `NeedLeaderElection` implemented by hand | Controllers built by the manager are leader-elected by default |
| Tests start informers on a fake clientset and drain the queue | Tests call `Reconcile` on the fake client; map functions and predicates are plain functions tested on their own |

## Why there is no `For()`

The obvious way to write the controller would be `For(&corev1.Secret{})`, but
then every request would be the Secret that changed, so an edit to a copy in
`pr-42` would reconcile `pr-42/regcred` instead of the source. Mapping every
Secret event to the source's name keeps one request per shared Secret, and the
workqueue collapses bursts (a namespace opting in, then a copy being created)
into one reconcile.

## Cost

Watching Secrets caches every Secret in the cluster in the operator's memory.
The client-go version did the same. If that ever matters, the cache can be
limited with a label selector per object in the manager's `cache.Options`,
at the price of not seeing foreign Secrets that block a copy.
