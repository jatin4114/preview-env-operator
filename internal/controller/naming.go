package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
	"github.com/jatin4114/preview-env-operator/internal/secretsync"
)

const (
	// ManagedByLabel marks every object this operator creates.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	managedByValue = "preview-env-operator"

	// OwnerUIDLabel holds the UID of the PreviewEnvironment an object belongs
	// to. A UID always fits in a label value; a namespace/name pair may not.
	OwnerUIDLabel = "preview.jatin4114.github.io/owner-uid"

	// OwnerAnnotation holds "<namespace>/<name>" of the owning
	// PreviewEnvironment, so events on our objects can be mapped back to it.
	OwnerAnnotation = "preview.jatin4114.github.io/owner"
)

// namespaceName returns the name of the namespace a PreviewEnvironment runs
// in. Names that would not fit in a DNS label are shortened and given a hash
// suffix so two long names cannot collide.
func namespaceName(env *previewv1alpha1.PreviewEnvironment) string {
	return fitLabel("preview-"+env.Namespace+"-"+env.Name, env)
}

// hostName returns the host env's Ingress serves under baseDomain. The
// namespace is part of the first label so two environments with the same name
// in different namespaces get different hosts.
func hostName(env *previewv1alpha1.PreviewEnvironment, baseDomain string) string {
	return fitLabel(env.Name+"-"+env.Namespace, env) + "." + baseDomain
}

// fitLabel returns name unchanged if it is a valid DNS label length, and
// otherwise shortens it and adds a hash of env's namespace and name.
func fitLabel(name string, env *previewv1alpha1.PreviewEnvironment) string {
	if len(name) <= validation.DNS1123LabelMaxLength {
		return name
	}
	sum := sha256.Sum256([]byte(env.Namespace + "/" + env.Name))
	suffix := hex.EncodeToString(sum[:])[:8]
	prefix := strings.TrimRight(name[:validation.DNS1123LabelMaxLength-len(suffix)-1], "-.")
	return prefix + "-" + suffix
}

// ownerLabels are put on everything created for env.
func ownerLabels(env *previewv1alpha1.PreviewEnvironment) map[string]string {
	return map[string]string{
		ManagedByLabel: managedByValue,
		OwnerUIDLabel:  string(env.UID),
	}
}

// ownerAnnotations point an object back at env.
func ownerAnnotations(env *previewv1alpha1.PreviewEnvironment) map[string]string {
	return map[string]string{
		OwnerAnnotation: types.NamespacedName{Namespace: env.Namespace, Name: env.Name}.String(),
	}
}

// namespaceLabels also opt the namespace in to receiving shared Secrets.
func namespaceLabels(env *previewv1alpha1.PreviewEnvironment) map[string]string {
	labels := ownerLabels(env)
	labels[secretsync.InjectLabel] = "true"
	return labels
}
