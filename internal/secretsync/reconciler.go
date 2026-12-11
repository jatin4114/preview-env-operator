package secretsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch

// Reconciler keeps copies of shared Secrets up to date. Each request names a
// Secret in the source namespace; events on its copies and on namespaces
// that opt in or out are mapped back to it.
type Reconciler struct {
	client.Client
	SourceNamespace string
}

// Reconcile brings the copies of one shared Secret in line with its source:
// every opted-in namespace gets an up-to-date copy and all other copies are
// removed.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	source, err := r.sharedSecret(ctx, req.Name)
	if err != nil {
		return ctrl.Result{}, err
	}

	var targets []string
	if source != nil {
		if targets, err = r.targetNamespaces(ctx); err != nil {
			return ctrl.Result{}, err
		}
	}

	var errs []error
	for _, namespace := range targets {
		errs = append(errs, r.applyCopy(ctx, source, namespace))
	}
	errs = append(errs, r.pruneCopies(ctx, req.Name, targets))
	return ctrl.Result{}, errors.Join(errs...)
}

// sharedSecret returns the source Secret called name, or nil if it has been
// deleted or is no longer shared.
func (r *Reconciler) sharedSecret(ctx context.Context, name string) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: r.SourceNamespace, Name: name}, &secret)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting source secret %s: %w", name, err)
	}
	if !isShared(&secret) {
		return nil, nil
	}
	return &secret, nil
}

// targetNamespaces returns the opted-in namespaces that can accept new objects.
func (r *Reconciler) targetNamespaces(ctx context.Context) ([]string, error) {
	var namespaces corev1.NamespaceList
	if err := r.List(ctx, &namespaces, client.MatchingLabels{InjectLabel: "true"}); err != nil {
		return nil, fmt.Errorf("listing namespaces: %w", err)
	}

	var targets []string
	for _, ns := range namespaces.Items {
		if ns.Name == r.SourceNamespace || ns.Status.Phase == corev1.NamespaceTerminating {
			continue
		}
		targets = append(targets, ns.Name)
	}
	return targets, nil
}

// applyCopy creates or updates the copy of source in namespace.
func (r *Reconciler) applyCopy(ctx context.Context, source *corev1.Secret, namespace string) error {
	logger := log.FromContext(ctx).WithValues("namespace", namespace)

	var existing corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: source.Name}, &existing)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, newCopy(source, namespace)); err != nil {
			return fmt.Errorf("creating secret %s/%s: %w", namespace, source.Name, err)
		}
		logger.Info("created secret copy")
		return nil
	case err != nil:
		return fmt.Errorf("getting secret %s/%s: %w", namespace, source.Name, err)
	case existing.Labels[SourceLabel] != source.Namespace:
		logger.Info("leaving existing secret alone, it is not a copy of ours")
		return nil
	case maps.EqualFunc(existing.Data, source.Data, bytes.Equal):
		// Writing anyway would raise an update event and bring us straight back.
		return nil
	}

	existing.Data = source.DeepCopy().Data
	metav1.SetMetaDataAnnotation(&existing.ObjectMeta, SyncedAtAnnotation, syncTime())
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("updating secret %s/%s: %w", namespace, source.Name, err)
	}
	logger.Info("updated secret copy")
	return nil
}

// pruneCopies deletes the copies called name outside the namespaces in keep.
func (r *Reconciler) pruneCopies(ctx context.Context, name string, keep []string) error {
	var copies corev1.SecretList
	if err := r.List(ctx, &copies, client.MatchingLabels{SourceLabel: r.SourceNamespace}); err != nil {
		return fmt.Errorf("listing secret copies: %w", err)
	}

	var errs []error
	for i := range copies.Items {
		secret := &copies.Items[i]
		if secret.Name != name || secret.Namespace == r.SourceNamespace || slices.Contains(keep, secret.Namespace) {
			continue
		}
		// The UID precondition protects a Secret that has since replaced the copy.
		err := r.Delete(ctx, secret, client.Preconditions{UID: &secret.UID})
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			errs = append(errs, fmt.Errorf("deleting secret %s/%s: %w", secret.Namespace, name, err))
		default:
			log.FromContext(ctx).Info("pruned secret copy", "namespace", secret.Namespace)
		}
	}
	return errors.Join(errs...)
}

// SetupWithManager registers the reconciler with mgr.
//
// Requests are keyed by the source Secret, so there is no For(): copies map
// back to their source by name, and a namespace that opts in or out queues
// every shared Secret.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("secretsync").
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.sourceRequest)).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(r.sharedSecretRequests),
			builder.WithPredicates(optInChanged())).
		Complete(r)
}

// sourceRequest maps a shared Secret or one of its copies to the source
// Secret's request. All other Secrets in the cluster are none of our business.
func (r *Reconciler) sourceRequest(_ context.Context, obj client.Object) []reconcile.Request {
	relevant := obj.GetLabels()[SourceLabel] == r.SourceNamespace
	if obj.GetNamespace() == r.SourceNamespace {
		// Queue even when the annotation was just removed: the copies must go.
		relevant = true
	}
	if !relevant {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: r.SourceNamespace, Name: obj.GetName()}}}
}

// sharedSecretRequests queues every shared Secret in the source namespace.
func (r *Reconciler) sharedSecretRequests(ctx context.Context, _ client.Object) []reconcile.Request {
	var secrets corev1.SecretList
	if err := r.List(ctx, &secrets, client.InNamespace(r.SourceNamespace)); err != nil {
		log.FromContext(ctx).Error(err, "listing shared secrets", "namespace", r.SourceNamespace)
		return nil
	}

	var requests []reconcile.Request
	for i := range secrets.Items {
		if isShared(&secrets.Items[i]) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&secrets.Items[i])})
		}
	}
	return requests
}

// optInChanged lets through namespaces that are created opted in and those
// whose opt-in label changes. Deleted namespaces take their copies with them.
func optInChanged() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return e.Object.GetLabels()[InjectLabel] == "true"
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			return (e.ObjectOld.GetLabels()[InjectLabel] == "true") != (e.ObjectNew.GetLabels()[InjectLabel] == "true")
		},
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}
