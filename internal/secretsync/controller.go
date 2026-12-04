// Package secretsync copies shared Secrets from a source namespace into every
// namespace that has opted in.
//
// It is written directly against client-go: shared informers feed a
// rate-limited workqueue, and a worker reconciles one Secret name at a time.
package secretsync

import (
	"context"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const resyncPeriod = 10 * time.Minute

// Controller keeps copies of shared Secrets up to date. The workqueue holds
// Secret names: a source Secret and all of its copies share one name.
type Controller struct {
	client          kubernetes.Interface
	sourceNamespace string

	factory    informers.SharedInformerFactory
	secrets    corelisters.SecretLister
	namespaces corelisters.NamespaceLister
	queue      workqueue.TypedRateLimitingInterface[string]
}

// NewController returns a Controller that shares Secrets found in
// sourceNamespace. Call Start to run it.
func NewController(client kubernetes.Interface, sourceNamespace string) (*Controller, error) {
	factory := informers.NewSharedInformerFactory(client, resyncPeriod)
	secrets := factory.Core().V1().Secrets()
	namespaces := factory.Core().V1().Namespaces()

	c := &Controller{
		client:          client,
		sourceNamespace: sourceNamespace,
		factory:         factory,
		secrets:         secrets.Lister(),
		namespaces:      namespaces.Lister(),
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(
			workqueue.DefaultTypedControllerRateLimiter[string](),
			workqueue.TypedRateLimitingQueueConfig[string]{Name: "secretsync"},
		),
	}

	_, err := secrets.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    c.enqueueSecret,
		UpdateFunc: func(_, obj any) { c.enqueueSecret(obj) },
		DeleteFunc: c.enqueueSecret,
	})
	if err != nil {
		return nil, fmt.Errorf("watching secrets: %w", err)
	}

	// A namespace can opt in at any time, so every namespace change means the
	// shared Secrets have to be looked at again.
	_, err = namespaces.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { c.enqueueSourceSecrets() },
		UpdateFunc: func(_, _ any) { c.enqueueSourceSecrets() },
	})
	if err != nil {
		return nil, fmt.Errorf("watching namespaces: %w", err)
	}

	return c, nil
}

// Start runs the controller until ctx is cancelled. It satisfies
// controller-runtime's manager.Runnable, so the manager owns its lifecycle.
func (c *Controller) Start(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("secretsync")
	ctx = log.IntoContext(ctx, logger)

	var workers sync.WaitGroup
	defer func() {
		c.queue.ShutDown()
		workers.Wait()
		c.factory.Shutdown()
	}()

	c.factory.StartWithContext(ctx)
	if err := c.factory.WaitForCacheSyncWithContext(ctx).AsError(); err != nil {
		return fmt.Errorf("waiting for informer caches: %w", err)
	}

	logger.Info("starting worker", "sourceNamespace", c.sourceNamespace)
	workers.Go(func() { wait.UntilWithContext(ctx, c.runWorker, time.Second) })

	<-ctx.Done()
	return nil
}

// NeedLeaderElection stops standby replicas from writing Secrets.
func (c *Controller) NeedLeaderElection() bool {
	return true
}

func (c *Controller) runWorker(ctx context.Context) {
	for c.processNextItem(ctx) {
	}
}

func (c *Controller) processNextItem(ctx context.Context) bool {
	name, shutdown := c.queue.Get()
	if shutdown {
		return false
	}
	defer c.queue.Done(name)

	if err := c.sync(ctx, name); err != nil {
		log.FromContext(ctx).Error(err, "sync failed, retrying", "secret", name)
		c.queue.AddRateLimited(name)
		return true
	}
	c.queue.Forget(name)
	return true
}

func (c *Controller) enqueueSecret(obj any) {
	key, err := cache.DeletionHandlingObjectToName(obj)
	if err != nil {
		utilruntime.HandleError(fmt.Errorf("getting name of %T: %w", obj, err))
		return
	}
	// Copies share their source's name, so a change in any namespace leads
	// back to the right source.
	c.queue.Add(key.Name)
}

func (c *Controller) enqueueSourceSecrets() {
	secrets, err := c.secrets.Secrets(c.sourceNamespace).List(labels.Everything())
	if err != nil {
		utilruntime.HandleError(fmt.Errorf("listing secrets in %s: %w", c.sourceNamespace, err))
		return
	}
	for _, secret := range secrets {
		c.queue.Add(secret.Name)
	}
}

func isShared(secret *corev1.Secret) bool {
	return secret.Annotations[SyncAnnotation] == "true"
}
