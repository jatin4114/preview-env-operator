package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PreviewEnvironmentSpec describes the app to run in a preview environment.
type PreviewEnvironmentSpec struct {
	// Image is the container image to run, usually tagged with the branch or
	// pull request it was built from.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:XValidation:rule="!self.matches('\\\\s')",message="image must not contain whitespace"
	Image string `json:"image"`

	// Port is the port the container listens on.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// TTL is how long the environment lives after it is created, as a Go
	// duration string such as "90m" or "24h", or a whole number of days or
	// weeks such as "3d" or "2w". Unset means it lives until deleted.
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$|^[0-9]+[dw]$`
	// +optional
	TTL string `json:"ttl,omitempty"`

	// Env holds extra environment variables for the container.
	// +kubebuilder:validation:MaxProperties=64
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[A-Za-z_][A-Za-z0-9_]*$'))",message="env names may hold only letters, digits and underscores, and must not start with a digit"
	// +optional
	Env map[string]string `json:"env,omitempty"`
}

// Phase is a coarse summary of where a preview environment is in its life.
// +kubebuilder:validation:Enum=Pending;Ready;Failed;Expired;Deleting
type Phase string

const (
	PhasePending  Phase = "Pending"
	PhaseReady    Phase = "Ready"
	PhaseFailed   Phase = "Failed"
	PhaseExpired  Phase = "Expired"
	PhaseDeleting Phase = "Deleting"
)

// Condition types reported in PreviewEnvironmentStatus.Conditions.
const (
	// ConditionReady is true once the app's Deployment is fully rolled out
	// and available.
	ConditionReady = "Ready"
	// ConditionProgressing is true while a rollout is under way.
	ConditionProgressing = "Progressing"
	// ConditionDegraded is true when the environment cannot be reconciled or
	// its rollout has stalled.
	ConditionDegraded = "Degraded"
)

// PreviewEnvironmentStatus is the observed state of a PreviewEnvironment.
type PreviewEnvironmentStatus struct {
	// Phase summarises the conditions below for humans.
	// +optional
	Phase Phase `json:"phase,omitempty"`

	// Namespace is the namespace created for this environment.
	// +optional
	Namespace string `json:"namespace,omitempty"`

	// URL is where the environment can be reached once it is ready.
	// +optional
	URL string `json:"url,omitempty"`

	// ExpiresAt is when the environment will be deleted, if it has a TTL.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// ObservedGeneration is the spec generation the status was computed from.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions hold the latest observations of the environment's state.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// PreviewEnvironment is a short-lived copy of an app, usually for one pull
// request, running in a namespace of its own.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=pe
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.status.expiresAt`
type PreviewEnvironment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PreviewEnvironmentSpec   `json:"spec"`
	Status PreviewEnvironmentStatus `json:"status,omitempty"`
}

// PreviewEnvironmentList contains a list of PreviewEnvironment.
// +kubebuilder:object:root=true
type PreviewEnvironmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PreviewEnvironment `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PreviewEnvironment{}, &PreviewEnvironmentList{})
}
