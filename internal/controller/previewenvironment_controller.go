// Package controller holds the reconciler that turns PreviewEnvironment
// objects into running preview environments.
package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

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
	return ctrl.Result{}, nil
}

// SetupWithManager registers the reconciler with mgr.
func (r *PreviewEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&previewv1alpha1.PreviewEnvironment{}).
		Named("previewenvironment").
		Complete(r)
}
