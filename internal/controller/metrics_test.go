package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func TestEnvironmentCollector(t *testing.T) {
	env := func(name string, phase previewv1alpha1.Phase) *previewv1alpha1.PreviewEnvironment {
		return &previewv1alpha1.PreviewEnvironment{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name},
			Status:     previewv1alpha1.PreviewEnvironmentStatus{Phase: phase},
		}
	}
	_, c := newTestReconciler(t,
		env("pr-1", previewv1alpha1.PhaseReady),
		env("pr-2", previewv1alpha1.PhaseReady),
		env("pr-3", previewv1alpha1.PhaseFailed),
		env("pr-4", ""),
	)

	want := `
# HELP preview_environments Preview environments that currently exist, by phase.
# TYPE preview_environments gauge
preview_environments{phase="Deleting"} 0
preview_environments{phase="Expired"} 0
preview_environments{phase="Failed"} 1
preview_environments{phase="Pending"} 1
preview_environments{phase="Ready"} 2
`
	if err := testutil.CollectAndCompare(NewEnvironmentCollector(c), strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

func TestExpiredEnvironmentIsCountedOnce(t *testing.T) {
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	env := &previewv1alpha1.PreviewEnvironment{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "default",
			Name:              "pr-42",
			UID:               "uid-42",
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:pr-42", Port: 8080, TTL: "1h"},
	}
	r, _ := newTestReconciler(t, env)
	r.Clock = clocktesting.NewFakePassiveClock(created.Add(time.Hour))
	before := testutil.ToFloat64(expiredTotal)

	// The first pass expires the environment, the second finalizes it and the
	// third finds it gone.
	key := client.ObjectKeyFromObject(env)
	for range 3 {
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("Reconcile() error = %v", err)
		}
	}

	if got := testutil.ToFloat64(expiredTotal) - before; got != 1 {
		t.Errorf("expired counter rose by %v, want 1", got)
	}
}
