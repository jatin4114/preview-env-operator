package controller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// expiryTime returns when env expires, or nil if it has no TTL. The TTL counts
// from creation, so editing the spec does not keep an environment alive.
func expiryTime(env *previewv1alpha1.PreviewEnvironment) (*metav1.Time, error) {
	if env.Spec.TTL == "" {
		return nil, nil
	}
	ttl, err := parseTTL(env.Spec.TTL)
	if err != nil {
		// Retrying cannot fix the spec; the next edit triggers a new reconcile.
		return nil, reconcile.TerminalError(fmt.Errorf("%w: ttl %q: %w", errInvalidSpec, env.Spec.TTL, err))
	}
	expiresAt := metav1.NewTime(env.CreationTimestamp.Add(ttl))
	return &expiresAt, nil
}

// longTTL matches TTLs given in whole days or weeks, which
// time.ParseDuration does not understand.
var longTTL = regexp.MustCompile(`^(\d+)([dw])$`)

// parseTTL parses a positive TTL such as "90m", "12h", "3d" or "2w". Preview
// environments usually live for days, and "72h" for three days gets old fast.
func parseTTL(s string) (time.Duration, error) {
	ttl, err := parseDuration(s)
	if err != nil {
		return 0, err
	}
	if ttl <= 0 {
		return 0, errors.New("must be positive")
	}
	return ttl, nil
}

func parseDuration(s string) (time.Duration, error) {
	if !strings.HasSuffix(s, "d") && !strings.HasSuffix(s, "w") {
		return time.ParseDuration(s)
	}
	m := longTTL.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New(`days and weeks must be whole numbers, such as "3d" or "2w"`)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, err
	}
	unit := 24 * time.Hour
	if m[2] == "w" {
		unit *= 7
	}
	return time.Duration(n) * unit, nil
}

// untilExpiry returns how long to wait before looking at an environment that
// expires at expiresAt again; zero means no timed requeue is needed.
func (r *PreviewEnvironmentReconciler) untilExpiry(expiresAt *metav1.Time) time.Duration {
	if expiresAt == nil {
		return 0
	}
	return max(expiresAt.Sub(r.now()), time.Second)
}

// expired reports whether an environment that expires at expiresAt is past
// its TTL.
func (r *PreviewEnvironmentReconciler) expired(expiresAt *metav1.Time) bool {
	return expiresAt != nil && !r.now().Before(expiresAt.Time)
}

// expire marks env as Expired and deletes it. The finalizer then removes its
// namespace like for any other deletion.
func (r *PreviewEnvironmentReconciler) expire(ctx context.Context, env *previewv1alpha1.PreviewEnvironment, expiresAt *metav1.Time) error {
	before := env.DeepCopy()
	env.Status.ExpiresAt = expiresAt
	env.Status.Phase = previewv1alpha1.PhaseExpired
	if err := r.patchStatus(ctx, env, before); err != nil {
		return err
	}

	log.FromContext(ctx).Info("preview environment expired, deleting it", "expiresAt", expiresAt.Time)
	if err := r.Delete(ctx, env); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("deleting expired environment: %w", err)
	}
	return nil
}

func (r *PreviewEnvironmentReconciler) now() time.Time {
	if r.Clock == nil {
		return time.Now()
	}
	return r.Clock.Now()
}
