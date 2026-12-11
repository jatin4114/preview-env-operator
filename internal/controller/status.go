package controller

import (
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// errInvalidSpec marks reconcile errors caused by a spec the operator cannot
// act on, as opposed to a failure talking to the cluster.
var errInvalidSpec = errors.New("invalid spec")

// serviceURL is the in-cluster address of the app in namespace.
func serviceURL(namespace string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local", appName, namespace)
}

// hostURL is the address of an app served by an Ingress on host.
func hostURL(host string) string {
	return "http://" + host
}

// setConditions records the Ready, Progressing and Degraded conditions for an
// environment whose last reconcile returned reconcileErr and whose Deployment
// is deploy (nil if it does not exist yet).
func setConditions(status *previewv1alpha1.PreviewEnvironmentStatus, generation int64, deploy *appsv1.Deployment, reconcileErr error) {
	set := func(condType string, s metav1.ConditionStatus, reason, message string) {
		meta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               condType,
			Status:             s,
			ObservedGeneration: generation,
			Reason:             reason,
			Message:            message,
		})
	}

	switch {
	case reconcileErr != nil:
		reason := "ReconcileFailed"
		if errors.Is(reconcileErr, errInvalidSpec) {
			reason = "InvalidSpec"
		}
		set(previewv1alpha1.ConditionDegraded, metav1.ConditionTrue, reason, reconcileErr.Error())
		set(previewv1alpha1.ConditionProgressing, metav1.ConditionFalse, reason, "Reconciling failed; see the Degraded condition.")
		set(previewv1alpha1.ConditionReady, metav1.ConditionFalse, reason, "Reconciling failed; see the Degraded condition.")
	case deploy == nil:
		set(previewv1alpha1.ConditionDegraded, metav1.ConditionFalse, "AsExpected", "")
		set(previewv1alpha1.ConditionProgressing, metav1.ConditionTrue, "Creating", "Waiting for the Deployment to be created.")
		set(previewv1alpha1.ConditionReady, metav1.ConditionFalse, "Creating", "Waiting for the Deployment to be created.")
	case rolloutStalled(deploy):
		msg := "The Deployment's rollout has stopped making progress; check its Pods."
		set(previewv1alpha1.ConditionDegraded, metav1.ConditionTrue, "RolloutStalled", msg)
		set(previewv1alpha1.ConditionProgressing, metav1.ConditionFalse, "RolloutStalled", msg)
		set(previewv1alpha1.ConditionReady, metav1.ConditionFalse, "RolloutStalled", msg)
	case !rolloutComplete(deploy):
		msg := fmt.Sprintf("%d of %d replicas updated and available.",
			deploy.Status.AvailableReplicas, ptr.Deref(deploy.Spec.Replicas, 1))
		set(previewv1alpha1.ConditionDegraded, metav1.ConditionFalse, "AsExpected", "")
		set(previewv1alpha1.ConditionProgressing, metav1.ConditionTrue, "RollingOut", msg)
		set(previewv1alpha1.ConditionReady, metav1.ConditionFalse, "RollingOut", msg)
	default:
		set(previewv1alpha1.ConditionDegraded, metav1.ConditionFalse, "AsExpected", "")
		set(previewv1alpha1.ConditionProgressing, metav1.ConditionFalse, "RolloutComplete", "")
		set(previewv1alpha1.ConditionReady, metav1.ConditionTrue, "Available", "The app is rolled out and available.")
	}
}

// rolloutComplete reports whether every desired replica runs the current Pod
// template and is available.
func rolloutComplete(d *appsv1.Deployment) bool {
	want := ptr.Deref(d.Spec.Replicas, 1)
	return d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas == want &&
		d.Status.AvailableReplicas == want
}

// rolloutStalled reports whether the Deployment controller gave up waiting
// for the rollout (for example because the image cannot be pulled).
func rolloutStalled(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentProgressing && c.Reason == "ProgressDeadlineExceeded" {
			return true
		}
	}
	return false
}

// phaseFor summarises conditions as a Phase.
func phaseFor(conditions []metav1.Condition) previewv1alpha1.Phase {
	switch {
	case meta.IsStatusConditionTrue(conditions, previewv1alpha1.ConditionDegraded):
		return previewv1alpha1.PhaseFailed
	case meta.IsStatusConditionTrue(conditions, previewv1alpha1.ConditionReady):
		return previewv1alpha1.PhaseReady
	default:
		return previewv1alpha1.PhasePending
	}
}
