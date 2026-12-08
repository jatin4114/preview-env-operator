package controller

import (
	"maps"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// appName names the Deployment and Service. Every environment has a namespace
// of its own, so a fixed name cannot clash.
const appName = "app"

// AppliedAtAnnotation records on the Pod template when the spec was last
// applied, so the Deployment's rollout history shows when each change landed.
const AppliedAtAnnotation = "preview.jatin4114.github.io/applied-at"

// selectorLabels pick out the app's Pods inside its namespace.
func selectorLabels() map[string]string {
	return map[string]string{"app.kubernetes.io/name": appName}
}

func appLabels(env *previewv1alpha1.PreviewEnvironment) map[string]string {
	labels := ownerLabels(env)
	maps.Copy(labels, selectorLabels())
	return labels
}

func objectMeta(env *previewv1alpha1.PreviewEnvironment, namespace string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:        appName,
		Namespace:   namespace,
		Labels:      appLabels(env),
		Annotations: ownerAnnotations(env),
	}
}

// buildDeployment returns the Deployment that runs env's image.
func buildDeployment(env *previewv1alpha1.PreviewEnvironment, namespace string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: objectMeta(env, namespace),
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To[int32](1),
			Selector: &metav1.LabelSelector{MatchLabels: selectorLabels()},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      appLabels(env),
					Annotations: map[string]string{AppliedAtAnnotation: time.Now().UTC().Format(time.RFC3339)},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  appName,
						Image: env.Spec.Image,
						Ports: []corev1.ContainerPort{{
							Name:          "http",
							ContainerPort: env.Spec.Port,
							Protocol:      corev1.ProtocolTCP,
						}},
						Env: envVars(env.Spec.Env),
					}},
				},
			},
		},
	}
}

// buildService returns the Service that exposes env's app on port 80.
func buildService(env *previewv1alpha1.PreviewEnvironment, namespace string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: objectMeta(env, namespace),
		Spec: corev1.ServiceSpec{
			Selector: selectorLabels(),
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Port:       80,
				TargetPort: intstr.FromString("http"),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}
}

// envVars turns a map into container env vars, sorted so the Pod template
// does not change between reconciles just because map order did.
func envVars(env map[string]string) []corev1.EnvVar {
	if len(env) == 0 {
		return nil
	}
	vars := make([]corev1.EnvVar, 0, len(env))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		vars = append(vars, corev1.EnvVar{Name: name, Value: env[name]})
	}
	return vars
}
