package controller

import (
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func TestReconcileTTL(t *testing.T) {
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		ttl         string
		now         time.Time
		wantDeleted bool
		wantRequeue time.Duration
	}{
		{name: "no ttl", now: created.Add(1000 * time.Hour)},
		{name: "not expired yet", ttl: "2h", now: created.Add(30 * time.Minute), wantRequeue: 90 * time.Minute},
		{name: "expired", ttl: "2h", now: created.Add(2 * time.Hour), wantDeleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := &previewv1alpha1.PreviewEnvironment{
				ObjectMeta: metav1.ObjectMeta{
					Namespace:         "default",
					Name:              "pr-42",
					UID:               "uid-42",
					CreationTimestamp: metav1.NewTime(created),
				},
				Spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:pr-42", Port: 8080, TTL: tt.ttl},
			}
			r, c := newTestReconciler(t, env)
			r.Clock = clocktesting.NewFakePassiveClock(tt.now)

			key := client.ObjectKeyFromObject(env)
			res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
			if err != nil {
				t.Fatalf("Reconcile() error = %v", err)
			}
			if res.RequeueAfter != tt.wantRequeue {
				t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, tt.wantRequeue)
			}

			var got previewv1alpha1.PreviewEnvironment
			if err := c.Get(t.Context(), key, &got); err != nil {
				t.Fatalf("getting environment: %v", err)
			}
			if deleted := !got.DeletionTimestamp.IsZero(); deleted != tt.wantDeleted {
				t.Errorf("deleted = %v, want %v", deleted, tt.wantDeleted)
			}
			if tt.wantDeleted && got.Status.Phase != previewv1alpha1.PhaseExpired {
				t.Errorf("phase = %q, want %q", got.Status.Phase, previewv1alpha1.PhaseExpired)
			}
			if tt.ttl != "" && !tt.wantDeleted {
				want := created.Add(2 * time.Hour)
				if got.Status.ExpiresAt == nil || !got.Status.ExpiresAt.Time.Equal(want) {
					t.Errorf("status.expiresAt = %v, want %v", got.Status.ExpiresAt, want)
				}
			}
		})
	}
}

func TestParseTTL(t *testing.T) {
	tests := []struct {
		in   string
		want time.Duration
	}{
		{in: "90m", want: 90 * time.Minute},
		{in: "1h30m", want: 90 * time.Minute},
		{in: "3d", want: 72 * time.Hour},
		{in: "2w", want: 14 * 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := parseTTL(tt.in)
			if err != nil {
				t.Fatalf("parseTTL(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("parseTTL(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseTTLRejectsBadInput(t *testing.T) {
	for _, in := range []string{"soon", "d", "1.5d", "-2d", "3days", "0s", "-1h"} {
		t.Run(in, func(t *testing.T) {
			if got, err := parseTTL(in); err == nil {
				t.Errorf("parseTTL(%q) = %v, want an error", in, got)
			}
		})
	}
}

func TestReconcileInvalidTTL(t *testing.T) {
	env := &previewv1alpha1.PreviewEnvironment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "pr-7", UID: "uid-7"},
		Spec:       previewv1alpha1.PreviewEnvironmentSpec{Image: "app:pr-7", Port: 8080, TTL: "1.5d"},
	}
	r, c := newTestReconciler(t, env)

	key := client.ObjectKeyFromObject(env)
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	if !errors.Is(err, reconcile.TerminalError(nil)) {
		t.Fatalf("Reconcile() error = %v, want a terminal error", err)
	}

	var got previewv1alpha1.PreviewEnvironment
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatalf("getting environment: %v", err)
	}
	if got.Status.Phase != previewv1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want %q", got.Status.Phase, previewv1alpha1.PhaseFailed)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, previewv1alpha1.ConditionDegraded)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "InvalidSpec" {
		t.Errorf("Degraded condition = %+v, want True with reason InvalidSpec", cond)
	}
}

func newTestReconciler(t *testing.T, objs ...client.Object) (*PreviewEnvironmentReconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := previewv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&previewv1alpha1.PreviewEnvironment{}).
		Build()
	return &PreviewEnvironmentReconciler{Client: c, Scheme: scheme}, c
}
