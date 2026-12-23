package controller

import (
	"context"
	"testing"

	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func TestEnvtestCreatesPreviewEnvironment(t *testing.T) {
	requireEnvtest(t)
	g := NewWithT(t)
	env := createEnvironment(t, "create")
	namespace := namespaceName(env)

	g.Eventually(func(g Gomega) {
		var ns corev1.Namespace
		g.Expect(k8sClient.Get(t.Context(), client.ObjectKey{Name: namespace}, &ns)).To(Succeed())
		g.Expect(ns.Labels).To(HaveKeyWithValue(OwnerUIDLabel, string(env.UID)))
	}).Should(Succeed())

	g.Eventually(func(g Gomega) {
		var deploy appsv1.Deployment
		g.Expect(k8sClient.Get(t.Context(), appKey(namespace), &deploy)).To(Succeed())
		g.Expect(deploy.Spec.Template.Spec.Containers).To(HaveLen(1))
		g.Expect(deploy.Spec.Template.Spec.Containers[0].Image).To(Equal(env.Spec.Image))

		var svc corev1.Service
		g.Expect(k8sClient.Get(t.Context(), appKey(namespace), &svc)).To(Succeed())
		g.Expect(svc.Spec.Ports).To(HaveLen(1))

		var ing networkingv1.Ingress
		g.Expect(k8sClient.Get(t.Context(), appKey(namespace), &ing)).To(Succeed())
		g.Expect(ing.Spec.Rules).To(HaveLen(1))
		g.Expect(ing.Spec.Rules[0].Host).To(Equal(hostName(env, envtestBaseDomain)))
	}).Should(Succeed())

	// envtest runs no Deployment controller, so the rollout never finishes.
	g.Eventually(func(g Gomega) {
		got := getEnvironment(g, env)
		g.Expect(got.Finalizers).To(ContainElement(cleanupFinalizer))
		g.Expect(got.Status.Namespace).To(Equal(namespace))
		g.Expect(got.Status.URL).To(Equal(hostURL(hostName(env, envtestBaseDomain))))
		g.Expect(got.Status.Phase).To(Equal(previewv1alpha1.PhasePending))
		g.Expect(meta.IsStatusConditionTrue(got.Status.Conditions, previewv1alpha1.ConditionProgressing)).To(BeTrue())
	}).Should(Succeed())
}

func TestEnvtestCacheSeesNewEnvironment(t *testing.T) {
	requireEnvtest(t)
	env := createEnvironment(t, "cache")

	g := NewWithT(t)
	g.Eventually(func() error {
		return cachedClient.Get(t.Context(), client.ObjectKeyFromObject(env), &previewv1alpha1.PreviewEnvironment{})
	}).Should(Succeed())
}

func TestEnvtestRollsOutSpecChanges(t *testing.T) {
	requireEnvtest(t)
	g := NewWithT(t)
	env := createEnvironment(t, "update")
	namespace := namespaceName(env)

	g.Eventually(func() error {
		return k8sClient.Get(t.Context(), appKey(namespace), &appsv1.Deployment{})
	}).Should(Succeed())

	g.Eventually(func() error {
		got := &previewv1alpha1.PreviewEnvironment{}
		if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(env), got); err != nil {
			return err
		}
		got.Spec.Image = "app:v2"
		return k8sClient.Update(t.Context(), got)
	}).Should(Succeed())

	g.Eventually(func(g Gomega) {
		var deploy appsv1.Deployment
		g.Expect(k8sClient.Get(t.Context(), appKey(namespace), &deploy)).To(Succeed())
		g.Expect(deploy.Spec.Template.Spec.Containers[0].Image).To(Equal("app:v2"))
	}).Should(Succeed())
}

func TestEnvtestDeleteRemovesNamespace(t *testing.T) {
	requireEnvtest(t)
	g := NewWithT(t)
	env := createEnvironment(t, "delete")
	namespace := namespaceName(env)

	g.Eventually(func(g Gomega) {
		g.Expect(getEnvironment(g, env).Finalizers).To(ContainElement(cleanupFinalizer))
		g.Expect(k8sClient.Get(t.Context(), client.ObjectKey{Name: namespace}, &corev1.Namespace{})).To(Succeed())
	}).Should(Succeed())

	g.Expect(k8sClient.Delete(t.Context(), env)).To(Succeed())

	// envtest has no namespace controller, so the namespace stays Terminating
	// and the finalizer keeps the environment around, as it should.
	g.Eventually(func(g Gomega) {
		var ns corev1.Namespace
		g.Expect(k8sClient.Get(t.Context(), client.ObjectKey{Name: namespace}, &ns)).To(Succeed())
		g.Expect(ns.DeletionTimestamp).NotTo(BeNil())

		got := getEnvironment(g, env)
		g.Expect(got.Status.Phase).To(Equal(previewv1alpha1.PhaseDeleting))
		g.Expect(controllerutil.ContainsFinalizer(got, cleanupFinalizer)).To(BeTrue())
	}).Should(Succeed())
}

func TestEnvtestRejectsInvalidSpec(t *testing.T) {
	requireEnvtest(t)

	tests := []struct {
		name string
		spec previewv1alpha1.PreviewEnvironmentSpec
	}{
		{name: "empty image", spec: previewv1alpha1.PreviewEnvironmentSpec{Port: 8080}},
		{name: "port out of range", spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:v1", Port: 70000}},
		{name: "ttl typo", spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:v1", Port: 8080, TTL: "two days"}},
		{name: "image with a space", spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app: v1", Port: 8080}},
		{name: "env name with a dash", spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:v1", Port: 8080, Env: map[string]string{"API-URL": "x"}}},
		{name: "env name starting with a digit", spec: previewv1alpha1.PreviewEnvironmentSpec{Image: "app:v1", Port: 8080, Env: map[string]string{"1PASS": "x"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := &previewv1alpha1.PreviewEnvironment{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", GenerateName: "invalid-"},
				Spec:       tt.spec,
			}
			err := k8sClient.Create(t.Context(), env)
			if !apierrors.IsInvalid(err) {
				t.Errorf("Create() error = %v, want Invalid", err)
			}
		})
	}
}

func TestEnvtestAcceptsValidEnvNames(t *testing.T) {
	requireEnvtest(t)
	env := &previewv1alpha1.PreviewEnvironment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", GenerateName: "valid-env-"},
		Spec: previewv1alpha1.PreviewEnvironmentSpec{
			Image: "ghcr.io/example/app:pr-42",
			Port:  8080,
			Env:   map[string]string{"API_URL": "x", "_DEBUG": "1", "LOG_LEVEL2": "info"},
		},
	}
	if err := k8sClient.Create(t.Context(), env); err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}
	t.Cleanup(func() { removeEnvironment(t, env) })
}

// createEnvironment creates a PreviewEnvironment in the default namespace and
// strips its finalizer when the test ends. Names are generated because
// envtest never finishes deleting namespaces: a reused name would find the
// previous run's namespace still there.
func createEnvironment(t *testing.T, prefix string) *previewv1alpha1.PreviewEnvironment {
	t.Helper()
	env := &previewv1alpha1.PreviewEnvironment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", GenerateName: prefix + "-"},
		Spec:       previewv1alpha1.PreviewEnvironmentSpec{Image: "app:v1", Port: 8080},
	}
	if err := k8sClient.Create(t.Context(), env); err != nil {
		t.Fatalf("creating environment: %v", err)
	}
	t.Cleanup(func() { removeEnvironment(t, env) })
	return env
}

// removeEnvironment deletes env and releases its finalizer, which would
// otherwise wait forever for a namespace envtest never finishes deleting.
func removeEnvironment(t *testing.T, env *previewv1alpha1.PreviewEnvironment) {
	t.Helper()
	// t.Context() is already cancelled while cleanups run.
	ctx := context.Background()
	if err := k8sClient.Delete(ctx, env); client.IgnoreNotFound(err) != nil {
		t.Errorf("deleting environment: %v", err)
		return
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var got previewv1alpha1.PreviewEnvironment
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(env), &got); err != nil {
			return err
		}
		if !controllerutil.RemoveFinalizer(&got, cleanupFinalizer) {
			return nil
		}
		return k8sClient.Update(ctx, &got)
	})
	if client.IgnoreNotFound(err) != nil {
		t.Errorf("removing finalizer: %v", err)
	}
}

func getEnvironment(g Gomega, env *previewv1alpha1.PreviewEnvironment) *previewv1alpha1.PreviewEnvironment {
	var got previewv1alpha1.PreviewEnvironment
	g.Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(env), &got)).To(Succeed())
	return &got
}

func appKey(namespace string) client.ObjectKey {
	return client.ObjectKey{Namespace: namespace, Name: appName}
}
