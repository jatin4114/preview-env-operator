package controller

import (
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func deployment(replicas, updated, available int32, conds ...appsv1.DeploymentCondition) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Generation: 2},
		Spec:       appsv1.DeploymentSpec{Replicas: ptr.To(replicas)},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 2,
			UpdatedReplicas:    updated,
			AvailableReplicas:  available,
			Conditions:         conds,
		},
	}
}

func TestSetConditions(t *testing.T) {
	tests := []struct {
		name         string
		deploy       *appsv1.Deployment
		err          error
		wantPhase    previewv1alpha1.Phase
		wantReady    metav1.ConditionStatus
		wantProgress metav1.ConditionStatus
		wantDegraded metav1.ConditionStatus
	}{
		{
			name:      "reconcile error",
			err:       errors.New("namespace taken"),
			wantPhase: previewv1alpha1.PhaseFailed,
			wantReady: metav1.ConditionFalse, wantProgress: metav1.ConditionFalse, wantDegraded: metav1.ConditionTrue,
		},
		{
			name:      "no deployment yet",
			wantPhase: previewv1alpha1.PhasePending,
			wantReady: metav1.ConditionFalse, wantProgress: metav1.ConditionTrue, wantDegraded: metav1.ConditionFalse,
		},
		{
			name:      "rolling out",
			deploy:    deployment(1, 1, 0),
			wantPhase: previewv1alpha1.PhasePending,
			wantReady: metav1.ConditionFalse, wantProgress: metav1.ConditionTrue, wantDegraded: metav1.ConditionFalse,
		},
		{
			name: "rollout stalled",
			deploy: deployment(1, 1, 0, appsv1.DeploymentCondition{
				Type: appsv1.DeploymentProgressing, Reason: "ProgressDeadlineExceeded",
			}),
			wantPhase: previewv1alpha1.PhaseFailed,
			wantReady: metav1.ConditionFalse, wantProgress: metav1.ConditionFalse, wantDegraded: metav1.ConditionTrue,
		},
		{
			name:      "available",
			deploy:    deployment(1, 1, 1),
			wantPhase: previewv1alpha1.PhaseReady,
			wantReady: metav1.ConditionTrue, wantProgress: metav1.ConditionFalse, wantDegraded: metav1.ConditionFalse,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var status previewv1alpha1.PreviewEnvironmentStatus
			setConditions(&status, 3, tt.deploy, tt.err)

			for condType, want := range map[string]metav1.ConditionStatus{
				previewv1alpha1.ConditionReady:       tt.wantReady,
				previewv1alpha1.ConditionProgressing: tt.wantProgress,
				previewv1alpha1.ConditionDegraded:    tt.wantDegraded,
			} {
				got := meta.FindStatusCondition(status.Conditions, condType)
				if got == nil {
					t.Fatalf("condition %s not set", condType)
				}
				if got.Status != want {
					t.Errorf("%s = %s, want %s", condType, got.Status, want)
				}
				if got.ObservedGeneration != 3 {
					t.Errorf("%s observedGeneration = %d, want 3", condType, got.ObservedGeneration)
				}
			}
			if got := phaseFor(status.Conditions); got != tt.wantPhase {
				t.Errorf("phase = %s, want %s", got, tt.wantPhase)
			}
		})
	}
}

func TestSetConditionsKeepsTransitionTime(t *testing.T) {
	var status previewv1alpha1.PreviewEnvironmentStatus
	setConditions(&status, 1, deployment(1, 1, 1), nil)
	first := meta.FindStatusCondition(status.Conditions, previewv1alpha1.ConditionReady).LastTransitionTime

	setConditions(&status, 1, deployment(1, 1, 1), nil)
	if got := meta.FindStatusCondition(status.Conditions, previewv1alpha1.ConditionReady).LastTransitionTime; !got.Equal(&first) {
		t.Errorf("LastTransitionTime changed from %v to %v without a status change", first, got)
	}
}
