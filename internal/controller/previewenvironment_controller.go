// Package controller holds the reconciler that turns PreviewEnvironment
// objects into running preview environments.
package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// PreviewEnvironmentReconciler reconciles PreviewEnvironment objects.
type PreviewEnvironmentReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// Reconcile moves the cluster towards the state described by one
// PreviewEnvironment.
func (r *PreviewEnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var env previewv1alpha1.PreviewEnvironment
	if err := r.Get(ctx, req.NamespacedName, &env); err != nil {
		// Deleted since the event was queued; nothing left to do.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	logger.V(1).Info("reconciling preview environment", "image", env.Spec.Image)

	if err := r.ensureNamespace(ctx, &env); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// ensureNamespace creates the namespace env runs in. A namespace of that name
// that belongs to something else is never adopted.
func (r *PreviewEnvironmentReconciler) ensureNamespace(ctx context.Context, env *previewv1alpha1.PreviewEnvironment) error {
	name := namespaceName(env)

	var ns corev1.Namespace
	err := r.Get(ctx, client.ObjectKey{Name: name}, &ns)
	switch {
	case apierrors.IsNotFound(err):
		ns = corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:        name,
				Labels:      namespaceLabels(env),
				Annotations: ownerAnnotations(env),
			},
		}
		if err := r.Create(ctx, &ns); err != nil {
			return fmt.Errorf("creating namespace %s: %w", name, err)
		}
		log.FromContext(ctx).Info("created namespace", "namespace", name)
		return nil
	case err != nil:
		return fmt.Errorf("getting namespace %s: %w", name, err)
	case ns.Labels[OwnerUIDLabel] != string(env.UID):
		// Retrying will not help until someone removes or renames it.
		return reconcile.TerminalError(fmt.Errorf("namespace %s already exists and is not managed by this environment", name))
	}
	return nil
}

// SetupWithManager registers the reconciler with mgr.
func (r *PreviewEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&previewv1alpha1.PreviewEnvironment{}).
		Named("previewenvironment").
		Complete(r)
}
