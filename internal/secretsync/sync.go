package secretsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/log"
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
	// SyncedAtAnnotation records on a copy when it was last synced.
	SyncedAtAnnotation = "preview.jatin4114.github.io/synced-at"
)

// sync brings the copies of one shared Secret in line with its source.
func (c *Controller) sync(ctx context.Context, name string) error {
	source, err := c.secrets.Secrets(c.sourceNamespace).Get(name)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("getting source secret %s: %w", name, err)
	}
	if !isShared(source) {
		return nil
	}

	targets, err := c.targetNamespaces()
	if err != nil {
		return err
	}

	var errs []error
	for _, namespace := range targets {
		errs = append(errs, c.applyCopy(ctx, source, namespace))
	}
	return errors.Join(errs...)
}

// targetNamespaces returns the opted-in namespaces that can accept new objects.
func (c *Controller) targetNamespaces() ([]string, error) {
	selector := labels.SelectorFromSet(labels.Set{InjectLabel: "true"})
	namespaces, err := c.namespaces.List(selector)
	if err != nil {
		return nil, fmt.Errorf("listing opted-in namespaces: %w", err)
	}

	var targets []string
	for _, ns := range namespaces {
		if ns.Name == c.sourceNamespace || ns.Status.Phase == corev1.NamespaceTerminating {
			continue
		}
		targets = append(targets, ns.Name)
	}
	return targets, nil
}

// applyCopy creates or updates the copy of source in namespace.
func (c *Controller) applyCopy(ctx context.Context, source *corev1.Secret, namespace string) error {
	logger := log.FromContext(ctx).WithValues("secret", source.Name, "namespace", namespace)
	client := c.client.CoreV1().Secrets(namespace)

	existing, err := c.secrets.Secrets(namespace).Get(source.Name)
	switch {
	case apierrors.IsNotFound(err):
		if _, err := client.Create(ctx, newCopy(source, namespace), metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("creating secret %s/%s: %w", namespace, source.Name, err)
		}
		logger.Info("created secret copy")
		return nil
	case err != nil:
		return fmt.Errorf("getting secret %s/%s: %w", namespace, source.Name, err)
	case existing.Labels[SourceLabel] != source.Namespace:
		logger.Info("leaving existing secret alone, it is not a copy of ours")
		return nil
	}

	updated := existing.DeepCopy()
	updated.Data = source.DeepCopy().Data
	metav1.SetMetaDataAnnotation(&updated.ObjectMeta, SyncedAtAnnotation, syncTime())
	if _, err := client.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("updating secret %s/%s: %w", namespace, source.Name, err)
	}
	logger.Info("updated secret copy")
	return nil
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
