// Package v1alpha1 contains the v1alpha1 API of the preview.jatin4114.github.io
// group.
// +kubebuilder:object:generate=true
// +groupName=preview.jatin4114.github.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group and version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "preview.jatin4114.github.io", Version: "v1alpha1"}

	// SchemeBuilder adds the types in this package to a scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the types in this group-version to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// addKnownTypes registers the PreviewEnvironment kinds and the shared meta
// types (ListOptions, DeleteOptions...) for this group-version.
func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &PreviewEnvironment{}, &PreviewEnvironmentList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
