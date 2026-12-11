// Package secretsync copies shared Secrets from a source namespace into every
// namespace that has opted in, and removes the copies again when the source
// or the namespace drops out.
package secretsync

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// SyncAnnotation set to "true" marks a Secret in the source namespace as
	// shared.
	SyncAnnotation = "preview.jatin4114.github.io/sync"
	// InjectLabel set to "true" opts a namespace in to receiving shared Secrets.
	InjectLabel = "preview.jatin4114.github.io/inject-secrets"
	// SourceLabel is put on every copy and names the namespace it came from.
	// Secrets without it are never overwritten.
	SourceLabel = "preview.jatin4114.github.io/synced-from"
	// SyncedAtAnnotation records on a copy when its data was last written.
	SyncedAtAnnotation = "preview.jatin4114.github.io/synced-at"
)

func isShared(secret *corev1.Secret) bool {
	return secret.Annotations[SyncAnnotation] == "true"
}

// newCopy builds a copy of source for namespace. Only the payload is carried
// over; the source's own labels, annotations and owners stay behind.
func newCopy(source *corev1.Secret, namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      source.Name,
			Namespace: namespace,
			Labels:    map[string]string{SourceLabel: source.Namespace},
			Annotations: map[string]string{
				SyncedAtAnnotation: syncTime(),
			},
		},
		Type: source.Type,
		Data: source.DeepCopy().Data,
	}
}

func syncTime() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
