package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func testEnvironment() *previewv1alpha1.PreviewEnvironment {
	return &previewv1alpha1.PreviewEnvironment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "pr-42", UID: "uid-42"},
		Spec: previewv1alpha1.PreviewEnvironmentSpec{
			Image: "app:pr-42",
			Port:  8080,
			Env:   map[string]string{"LOG_LEVEL": "debug", "API_URL": "http://api"},
		},
	}
}

func TestMutateDeployment(t *testing.T) {
	env := testEnvironment()

	tests := []struct {
		name     string
		existing *appsv1.Deployment
		check    func(t *testing.T, d *appsv1.Deployment)
	}{
		{
			name:     "new deployment",
			existing: &appsv1.Deployment{},
			check: func(t *testing.T, d *appsv1.Deployment) {
				if got := ptr.Deref(d.Spec.Replicas, 0); got != 1 {
					t.Errorf("replicas = %d, want 1", got)
				}
				if d.Spec.Selector == nil || !equality.Semantic.DeepEqual(d.Spec.Selector.MatchLabels, selectorLabels()) {
					t.Errorf("selector = %v, want %v", d.Spec.Selector, selectorLabels())
				}
				for k, v := range selectorLabels() {
					if d.Spec.Template.Labels[k] != v {
						t.Errorf("pod template label %s = %q, want %q: the selector would not match", k, d.Spec.Template.Labels[k], v)
					}
				}
			},
		},
		{
			name: "keeps replicas set by someone else",
			existing: &appsv1.Deployment{Spec: appsv1.DeploymentSpec{
				Replicas: ptr.To[int32](3),
				Selector: &metav1.LabelSelector{MatchLabels: selectorLabels()},
			}},
			check: func(t *testing.T, d *appsv1.Deployment) {
				if got := ptr.Deref(d.Spec.Replicas, 0); got != 3 {
					t.Errorf("replicas = %d, want 3", got)
				}
			},
		},
		{
			name: "keeps injected sidecars and foreign labels",
			existing: &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "web"}},
				Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "proxy", Image: "envoy"},
						{Name: appName, Image: "app:old", ImagePullPolicy: corev1.PullIfNotPresent},
					},
				}}},
			},
			check: func(t *testing.T, d *appsv1.Deployment) {
				if d.Labels["team"] != "web" {
					t.Errorf("foreign label dropped: %v", d.Labels)
				}
				containers := d.Spec.Template.Spec.Containers
				if len(containers) != 2 || containers[0].Name != "proxy" {
					t.Fatalf("containers = %v, want proxy and app", containers)
				}
				if containers[1].Image != env.Spec.Image {
					t.Errorf("image = %q, want %q", containers[1].Image, env.Spec.Image)
				}
				if containers[1].ImagePullPolicy != corev1.PullIfNotPresent {
					t.Errorf("server-defaulted pull policy was cleared")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := tt.existing
			mutateDeployment(d, env)

			c := appContainer(&d.Spec.Template.Spec)
			if c.Image != env.Spec.Image {
				t.Errorf("image = %q, want %q", c.Image, env.Spec.Image)
			}
			if len(c.Ports) != 1 || c.Ports[0].ContainerPort != env.Spec.Port || c.Ports[0].Name != "http" {
				t.Errorf("ports = %v, want http on %d", c.Ports, env.Spec.Port)
			}
			if d.Annotations[OwnerAnnotation] == "" {
				t.Errorf("owner annotation missing: %v", d.Annotations)
			}
			tt.check(t, d)

			again := d.DeepCopy()
			mutateDeployment(again, env)
			if !equality.Semantic.DeepEqual(d, again) {
				t.Errorf("second mutate changed the Deployment; every reconcile would write it")
			}
		})
	}
}

func TestMutateService(t *testing.T) {
	env := testEnvironment()

	tests := []struct {
		name     string
		existing *corev1.Service
	}{
		{name: "new service", existing: &corev1.Service{}},
		{
			name: "keeps fields the API server assigned",
			existing: &corev1.Service{Spec: corev1.ServiceSpec{
				ClusterIP:  "10.96.0.12",
				ClusterIPs: []string{"10.96.0.12"},
				Type:       corev1.ServiceTypeClusterIP,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := tt.existing
			clusterIP := svc.Spec.ClusterIP
			mutateService(svc, env)

			if !equality.Semantic.DeepEqual(svc.Spec.Selector, selectorLabels()) {
				t.Errorf("selector = %v, want %v", svc.Spec.Selector, selectorLabels())
			}
			want := []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromString("http"), Protocol: corev1.ProtocolTCP}}
			if !equality.Semantic.DeepEqual(svc.Spec.Ports, want) {
				t.Errorf("ports = %v, want %v", svc.Spec.Ports, want)
			}
			if svc.Spec.ClusterIP != clusterIP {
				t.Errorf("clusterIP = %q, want %q", svc.Spec.ClusterIP, clusterIP)
			}
		})
	}
}

func TestMutateIngress(t *testing.T) {
	env := testEnvironment()
	const host = "pr-42-default.preview.test"

	tests := []struct {
		name      string
		existing  *networkingv1.Ingress
		className string
		wantClass *string
	}{
		{name: "no class configured", existing: &networkingv1.Ingress{}},
		{
			name: "keeps class filled in by the default IngressClass",
			existing: &networkingv1.Ingress{Spec: networkingv1.IngressSpec{
				IngressClassName: ptr.To("nginx"),
			}},
			wantClass: ptr.To("nginx"),
		},
		{
			name:      "configured class wins",
			existing:  &networkingv1.Ingress{Spec: networkingv1.IngressSpec{IngressClassName: ptr.To("nginx")}},
			className: "traefik",
			wantClass: ptr.To("traefik"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ing := tt.existing
			mutateIngress(ing, env, host, tt.className)

			if !equality.Semantic.DeepEqual(ing.Spec.IngressClassName, tt.wantClass) {
				t.Errorf("ingressClassName = %v, want %v", ptr.Deref(ing.Spec.IngressClassName, "<nil>"), ptr.Deref(tt.wantClass, "<nil>"))
			}
			if len(ing.Spec.Rules) != 1 || ing.Spec.Rules[0].Host != host {
				t.Fatalf("rules = %v, want one rule for %s", ing.Spec.Rules, host)
			}
			paths := ing.Spec.Rules[0].HTTP.Paths
			if len(paths) != 1 || paths[0].Backend.Service == nil || paths[0].Backend.Service.Name != appName ||
				paths[0].Backend.Service.Port.Name != "http" {
				t.Errorf("paths = %v, want / routed to %s:http", paths, appName)
			}
		})
	}
}

func TestEnvVars(t *testing.T) {
	tests := []struct {
		name string
		in   map[string]string
		want []corev1.EnvVar
	}{
		{name: "nil", in: nil, want: nil},
		{name: "empty", in: map[string]string{}, want: nil},
		{
			name: "sorted by name",
			in:   map[string]string{"B": "2", "A": "1", "C": "3"},
			want: []corev1.EnvVar{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}, {Name: "C", Value: "3"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := envVars(tt.in); !equality.Semantic.DeepEqual(got, tt.want) {
				t.Errorf("envVars(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
