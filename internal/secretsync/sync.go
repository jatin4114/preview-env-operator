package secretsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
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
	// SyncedAtAnnotation records on a copy when its data was last written.
	SyncedAtAnnotation = "preview.jatin4114.github.io/synced-at"
)

// sync brings the copies of one shared Secret in line with its source: every
// opted-in namespace gets an up-to-date copy and all other copies are removed.
func (c *Controller) sync(ctx context.Context, name string) error {
	source, err := c.sharedSecret(name)
	if err != nil {
		return err
	}

	var targets []string
	if source != nil {
		if targets, err = c.targetNamespaces(); err != nil {
			return err
		}
	}

	var errs []error
	for _, namespace := range targets {
		errs = append(errs, c.applyCopy(ctx, source, namespace))
	}
	errs = append(errs, c.pruneCopies(ctx, name, targets))
	return errors.Join(errs...)
}

// sharedSecret returns the source Secret called name, or nil if it has been
// deleted or is no longer shared.
func (c *Controller) sharedSecret(name string) (*corev1.Secret, error) {
	secret, err := c.secrets.Secrets(c.sourceNamespace).Get(name)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting source secret %s: %w", name, err)
	}
	if !isShared(secret) {
		return nil, nil
	}
	return secret, nil
}

// targetNamespaces returns the opted-in namespaces that can accept new objects.
func (c *Controller) targetNamespaces() ([]string, error) {
	namespaces, err := c.namespaces.List(labels.Everything())
	if err != nil {
		return nil, fmt.Errorf("listing namespaces: %w", err)
	}

	var targets []string
	for _, ns := range namespaces {
		if !optedIn(ns) || ns.Name == c.sourceNamespace || ns.Status.Phase == corev1.NamespaceTerminating {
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
	case maps.EqualFunc(existing.Data, source.Data, bytes.Equal):
		// Writing anyway would raise an update event and bring us straight back.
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

// pruneCopies deletes the copies called name outside the namespaces in keep.
func (c *Controller) pruneCopies(ctx context.Context, name string, keep []string) error {
	selector := labels.SelectorFromSet(labels.Set{SourceLabel: c.sourceNamespace})
	copies, err := c.secrets.List(selector)
	if err != nil {
		return fmt.Errorf("listing secret copies: %w", err)
	}

	var errs []error
	for _, secret := range copies {
		if secret.Name != name || secret.Namespace == c.sourceNamespace || slices.Contains(keep, secret.Namespace) {
			continue
		}
		// The UID precondition protects a Secret that has since replaced the copy.
		err := c.client.CoreV1().Secrets(secret.Namespace).Delete(ctx, name, metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{UID: &secret.UID},
		})
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			errs = append(errs, fmt.Errorf("deleting secret %s/%s: %w", secret.Namespace, name, err))
		default:
			log.FromContext(ctx).Info("pruned secret copy", "secret", name, "namespace", secret.Namespace)
		}
	}
	return errors.Join(errs...)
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
