package controller

import (
	"maps"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// appName names the Deployment and Service. Every environment has a namespace
// of its own, so a fixed name cannot clash.
const appName = "app"

// The mutate functions below set only the fields this operator owns and leave
// everything else (server defaults, fields set by other controllers) as it
// is. That keeps controllerutil.CreateOrUpdate from seeing a difference, and
// writing, when the spec has not changed.

// selectorLabels pick out the app's Pods inside its namespace.
func selectorLabels() map[string]string {
	return map[string]string{"app.kubernetes.io/name": appName}
}

func appLabels(env *previewv1alpha1.PreviewEnvironment) map[string]string {
	labels := ownerLabels(env)
	maps.Copy(labels, selectorLabels())
	return labels
}

// merged returns dst with every entry of src added, allocating dst if needed.
func merged(dst, src map[string]string) map[string]string {
	if dst == nil {
		dst = make(map[string]string, len(src))
	}
	maps.Copy(dst, src)
	return dst
}

func setAppMeta(meta *metav1.ObjectMeta, env *previewv1alpha1.PreviewEnvironment) {
	meta.Labels = merged(meta.Labels, appLabels(env))
	meta.Annotations = merged(meta.Annotations, ownerAnnotations(env))
}

// mutateDeployment makes d run env's image.
func mutateDeployment(d *appsv1.Deployment, env *previewv1alpha1.PreviewEnvironment) {
	setAppMeta(&d.ObjectMeta, env)

	// The selector cannot change after creation, and replicas are left to
	// whoever scales the Deployment afterwards.
	if d.Spec.Selector == nil {
		d.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorLabels()}
	}
	if d.Spec.Replicas == nil {
		d.Spec.Replicas = ptr.To[int32](1)
	}

	tmpl := &d.Spec.Template
	tmpl.Labels = merged(tmpl.Labels, appLabels(env))

	c := appContainer(&tmpl.Spec)
	c.Image = env.Spec.Image
	c.Ports = []corev1.ContainerPort{{
		Name:          "http",
		ContainerPort: env.Spec.Port,
		Protocol:      corev1.ProtocolTCP,
	}}
	c.Env = envVars(env.Spec.Env)
}

// appContainer returns the app's container in spec, adding it if missing.
func appContainer(spec *corev1.PodSpec) *corev1.Container {
	for i := range spec.Containers {
		if spec.Containers[i].Name == appName {
			return &spec.Containers[i]
		}
	}
	spec.Containers = append(spec.Containers, corev1.Container{Name: appName})
	return &spec.Containers[len(spec.Containers)-1]
}

// mutateService makes svc expose env's app on port 80.
func mutateService(svc *corev1.Service, env *previewv1alpha1.PreviewEnvironment) {
	setAppMeta(&svc.ObjectMeta, env)
	svc.Spec.Selector = selectorLabels()
	svc.Spec.Ports = []corev1.ServicePort{{
		Name:       "http",
		Port:       80,
		TargetPort: intstr.FromString("http"),
		Protocol:   corev1.ProtocolTCP,
	}}
}

// mutateIngress routes host to the app's Service. className is only set when
// configured: leaving it alone otherwise lets the cluster's default
// IngressClass fill it in without us reverting it on the next reconcile.
func mutateIngress(ing *networkingv1.Ingress, env *previewv1alpha1.PreviewEnvironment, host, className string) {
	setAppMeta(&ing.ObjectMeta, env)
	if className != "" {
		ing.Spec.IngressClassName = ptr.To(className)
	}
	ing.Spec.Rules = []networkingv1.IngressRule{{
		Host: host,
		IngressRuleValue: networkingv1.IngressRuleValue{
			HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{
					Path:     "/",
					PathType: ptr.To(networkingv1.PathTypePrefix),
					Backend: networkingv1.IngressBackend{
						Service: &networkingv1.IngressServiceBackend{
							Name: appName,
							Port: networkingv1.ServiceBackendPort{Name: "http"},
						},
					},
				}},
			},
		},
	}}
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
