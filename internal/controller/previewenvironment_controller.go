// Package controller holds the reconciler that turns PreviewEnvironment
// objects into running preview environments.
package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// cleanupFinalizer holds a PreviewEnvironment until its namespace is gone.
// Owner references cannot do this job: a cluster-scoped Namespace cannot be
// owned by a namespaced object.
const cleanupFinalizer = "preview.jatin4114.github.io/cleanup"

// PreviewEnvironmentReconciler reconciles PreviewEnvironment objects.
type PreviewEnvironmentReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// IngressBaseDomain is the domain environments are served under, as
	// <name>-<namespace>.<IngressBaseDomain>. Empty means no Ingress is
	// created and the environment is only reachable inside the cluster.
	IngressBaseDomain string
	// IngressClassName selects the ingress controller. Empty means the
	// cluster's default IngressClass.
	IngressClassName string

	// Clock decides when environments expire. Nil means the system clock.
	Clock clock.PassiveClock
}

// +kubebuilder:rbac:groups=preview.jatin4114.github.io,resources=previewenvironments,verbs=get;list;watch;update;patch;delete
// +kubebuilder:rbac:groups=preview.jatin4114.github.io,resources=previewenvironments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=preview.jatin4114.github.io,resources=previewenvironments/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch;create;update;patch

// Reconcile moves the cluster towards the state described by one
// PreviewEnvironment.
func (r *PreviewEnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var env previewv1alpha1.PreviewEnvironment
	if err := r.Get(ctx, req.NamespacedName, &env); err != nil {
		// Deleted since the event was queued; nothing left to do.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !env.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &env)
	}
	if controllerutil.AddFinalizer(&env, cleanupFinalizer) {
		if err := r.Update(ctx, &env); err != nil {
			return ctrl.Result{}, fmt.Errorf("adding finalizer: %w", err)
		}
	}

	logger.V(1).Info("reconciling preview environment", "image", env.Spec.Image)

	expiresAt, reconcileErr := expiryTime(&env)
	if r.expired(expiresAt) {
		return ctrl.Result{}, r.expire(ctx, &env, expiresAt)
	}

	namespace := namespaceName(&env)
	if reconcileErr == nil {
		reconcileErr = r.ensureNamespace(ctx, &env)
	}
	if reconcileErr == nil {
		reconcileErr = r.reconcileApp(ctx, &env, namespace)
	}

	// Report the outcome even when reconciling failed, so the failure shows
	// up on the object and not only in the operator's logs.
	if err := r.updateStatus(ctx, &env, namespace, expiresAt, reconcileErr); err != nil {
		return ctrl.Result{}, errors.Join(reconcileErr, err)
	}
	if reconcileErr != nil {
		return ctrl.Result{}, reconcileErr
	}
	// Nothing else triggers a reconcile when the TTL runs out, so ask to be
	// woken up then.
	return ctrl.Result{RequeueAfter: r.untilExpiry(expiresAt)}, nil
}

// updateStatus recomputes env's status and writes it if it changed.
func (r *PreviewEnvironmentReconciler) updateStatus(ctx context.Context, env *previewv1alpha1.PreviewEnvironment, namespace string, expiresAt *metav1.Time, reconcileErr error) error {
	var deploy *appsv1.Deployment
	if reconcileErr == nil {
		deploy = &appsv1.Deployment{}
		err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: appName}, deploy)
		switch {
		case apierrors.IsNotFound(err):
			deploy = nil
		case err != nil:
			return fmt.Errorf("getting deployment: %w", err)
		}
	}

	before := env.DeepCopy()
	env.Status.Namespace = namespace
	env.Status.URL = r.appURL(env, namespace)
	env.Status.ExpiresAt = expiresAt
	env.Status.ObservedGeneration = env.Generation
	setConditions(&env.Status, env.Generation, deploy, reconcileErr)
	env.Status.Phase = phaseFor(env.Status.Conditions)

	return r.patchStatus(ctx, env, before)
}

// patchStatus sends the difference between before and env's status, if any.
func (r *PreviewEnvironmentReconciler) patchStatus(ctx context.Context, env, before *previewv1alpha1.PreviewEnvironment) error {
	if equality.Semantic.DeepEqual(before.Status, env.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, env, client.MergeFrom(before)); err != nil {
		return fmt.Errorf("updating status: %w", err)
	}
	return nil
}

// reconcileApp creates or updates the Deployment and Service that run env's
// app in namespace.
func (r *PreviewEnvironmentReconciler) reconcileApp(ctx context.Context, env *previewv1alpha1.PreviewEnvironment, namespace string) error {
	deploy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: namespace}}
	if err := r.createOrUpdate(ctx, deploy, func() error {
		mutateDeployment(deploy, env)
		return nil
	}); err != nil {
		return err
	}

	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: namespace}}
	if err := r.createOrUpdate(ctx, svc, func() error {
		mutateService(svc, env)
		return nil
	}); err != nil {
		return err
	}

	if r.IngressBaseDomain == "" {
		return nil
	}
	ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: namespace}}
	return r.createOrUpdate(ctx, ing, func() error {
		mutateIngress(ing, env, hostName(env, r.IngressBaseDomain), r.IngressClassName)
		return nil
	})
}

// appURL is where env's app can be reached: its Ingress host if Ingress is
// enabled, its in-cluster Service address otherwise.
func (r *PreviewEnvironmentReconciler) appURL(env *previewv1alpha1.PreviewEnvironment, namespace string) string {
	if r.IngressBaseDomain == "" {
		return serviceURL(namespace)
	}
	return hostURL(hostName(env, r.IngressBaseDomain))
}

// createOrUpdate applies mutate to obj and writes it only if that changed
// anything, so a reconcile with nothing to do sends no writes.
func (r *PreviewEnvironmentReconciler) createOrUpdate(ctx context.Context, obj client.Object, mutate controllerutil.MutateFn) error {
	key := client.ObjectKeyFromObject(obj)
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, obj, mutate)
	if err != nil {
		return fmt.Errorf("applying %T %s: %w", obj, key, err)
	}
	if op != controllerutil.OperationResultNone {
		log.FromContext(ctx).Info("applied object", "kind", fmt.Sprintf("%T", obj), "object", key, "operation", op)
	}
	return nil
}

// finalize deletes the namespaces env created and releases env once they are
// gone. Namespace deletion is asynchronous; the namespace watch brings us back
// when it finishes.
func (r *PreviewEnvironmentReconciler) finalize(ctx context.Context, env *previewv1alpha1.PreviewEnvironment) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(env, cleanupFinalizer) {
		return ctrl.Result{}, nil
	}

	// Keep Expired so it stays visible why the environment is going away.
	if env.Status.Phase != previewv1alpha1.PhaseDeleting && env.Status.Phase != previewv1alpha1.PhaseExpired {
		before := env.DeepCopy()
		env.Status.Phase = previewv1alpha1.PhaseDeleting
		if err := r.patchStatus(ctx, env, before); err != nil {
			return ctrl.Result{}, err
		}
	}

	remaining, err := r.deleteNamespaces(ctx, env)
	if err != nil {
		return ctrl.Result{}, err
	}
	if remaining > 0 {
		log.FromContext(ctx).Info("waiting for namespaces to be deleted", "remaining", remaining)
		return ctrl.Result{}, nil
	}

	controllerutil.RemoveFinalizer(env, cleanupFinalizer)
	if err := r.Update(ctx, env); err != nil {
		return ctrl.Result{}, fmt.Errorf("removing finalizer: %w", err)
	}
	// Counted here rather than where the delete is issued: that can run again
	// on a stale read, while this update succeeds only once per object.
	if env.Status.Phase == previewv1alpha1.PhaseExpired {
		expiredTotal.Inc()
	}
	return ctrl.Result{}, nil
}

// deleteNamespaces deletes every namespace labelled as belonging to env and
// returns how many still exist.
func (r *PreviewEnvironmentReconciler) deleteNamespaces(ctx context.Context, env *previewv1alpha1.PreviewEnvironment) (int, error) {
	var namespaces corev1.NamespaceList
	if err := r.List(ctx, &namespaces, client.MatchingLabels{OwnerUIDLabel: string(env.UID)}); err != nil {
		return 0, fmt.Errorf("listing namespaces: %w", err)
	}

	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		if !ns.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, ns); client.IgnoreNotFound(err) != nil {
			return 0, fmt.Errorf("deleting namespace %s: %w", ns.Name, err)
		}
		log.FromContext(ctx).Info("deleting namespace", "namespace", ns.Name)
	}
	return len(namespaces.Items), nil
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
//
// The namespace, Deployment, Service and Ingress live outside their
// PreviewEnvironment's namespace, so Owns() cannot map their events back; the
// owner annotation does that instead.
func (r *PreviewEnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	toOwner := handler.EnqueueRequestsFromMapFunc(ownerRequest)
	return ctrl.NewControllerManagedBy(mgr).
		For(&previewv1alpha1.PreviewEnvironment{}).
		Watches(&corev1.Namespace{}, toOwner).
		Watches(&appsv1.Deployment{}, toOwner).
		Watches(&corev1.Service{}, toOwner).
		Watches(&networkingv1.Ingress{}, toOwner).
		Named("previewenvironment").
		Complete(r)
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
