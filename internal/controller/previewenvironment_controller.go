// Package controller holds the reconciler that turns PreviewEnvironment
// objects into running preview environments.
package controller

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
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

	namespace := namespaceName(&env)
	for _, obj := range []client.Object{buildDeployment(&env, namespace), buildService(&env, namespace)} {
		if err := r.createIfMissing(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

// createIfMissing creates obj unless an object with its name already exists.
func (r *PreviewEnvironmentReconciler) createIfMissing(ctx context.Context, obj client.Object) error {
	kind := fmt.Sprintf("%T", obj)
	key := client.ObjectKeyFromObject(obj)

	existing := obj.DeepCopyObject().(client.Object)
	err := r.Get(ctx, key, existing)
	switch {
	case err == nil:
		return nil
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("getting %s %s: %w", kind, key, err)
	}

	if err := r.Create(ctx, obj); err != nil {
		return fmt.Errorf("creating %s %s: %w", kind, key, err)
	}
	log.FromContext(ctx).Info("created object", "kind", kind, "object", key)
	return nil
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
				Name:            name,
				Labels:          namespaceLabels(env),
				Annotations:     ownerAnnotations(env),
				OwnerReferences: []metav1.OwnerReference{ownerReference(env)},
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
//
// The Deployment and Service live in another namespace than their
// PreviewEnvironment, so Owns() cannot map their events back; the owner
// annotation does that instead.
func (r *PreviewEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	toOwner := handler.EnqueueRequestsFromMapFunc(ownerRequest)
	return ctrl.NewControllerManagedBy(mgr).
		For(&previewv1alpha1.PreviewEnvironment{}).
		Watches(&appsv1.Deployment{}, toOwner).
		Watches(&corev1.Service{}, toOwner).
		Named("previewenvironment").
		Complete(r)
}

// ownerReference makes env the owner of its namespace, so deleting the
// environment lets the garbage collector remove the namespace and everything
// in it.
func ownerReference(env *previewv1alpha1.PreviewEnvironment) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion:         previewv1alpha1.GroupVersion.String(),
		Kind:               "PreviewEnvironment",
		Name:               env.Name,
		UID:                env.UID,
		Controller:         ptr.To(true),
		BlockOwnerDeletion: ptr.To(true),
	}
}

// ownerRequest maps an object we created to the PreviewEnvironment it
// belongs to.
func ownerRequest(_ context.Context, obj client.Object) []reconcile.Request {
	owner, ok := obj.GetAnnotations()[OwnerAnnotation]
	if !ok || obj.GetLabels()[ManagedByLabel] != managedByValue {
		return nil
	}
	namespace, name, found := strings.Cut(owner, string(types.Separator))
	if !found {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}}}
}
