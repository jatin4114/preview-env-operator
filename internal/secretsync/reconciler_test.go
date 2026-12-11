package secretsync

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func TestReconcileCopiesIntoOptedInNamespaces(t *testing.T) {
	r, c := newTestReconciler(t, nil,
		sharedSecret("regcred", "token-v1"),
		namespace(sourceNS, true),
		namespace("pr-1", true),
		namespace("pr-2", true),
		namespace("other", false),
		terminating(namespace("pr-old", true)),
	)

	reconcileSecret(t, r, "regcred")

	for _, ns := range []string{"pr-1", "pr-2"} {
		got := mustGetSecret(t, c, ns, "regcred")
		if string(got.Data["token"]) != "token-v1" {
			t.Errorf("%s: token = %q, want %q", ns, got.Data["token"], "token-v1")
		}
		if got.Labels[SourceLabel] != sourceNS {
			t.Errorf("%s: %s label = %q, want %q", ns, SourceLabel, got.Labels[SourceLabel], sourceNS)
		}
	}
	for _, ns := range []string{"other", "pr-old"} {
		assertSecretGone(t, c, ns, "regcred")
	}
}

func TestReconcileUpdatesDriftedCopy(t *testing.T) {
	r, c := newTestReconciler(t, nil,
		sharedSecret("regcred", "token-v2"),
		copyOf("regcred", "pr-1", "token-v1"),
		namespace("pr-1", true),
	)

	reconcileSecret(t, r, "regcred")

	got := mustGetSecret(t, c, "pr-1", "regcred")
	if string(got.Data["token"]) != "token-v2" {
		t.Errorf("token = %q, want %q", got.Data["token"], "token-v2")
	}
	if got.Annotations[SyncedAtAnnotation] == "" {
		t.Errorf("%s annotation not set after update", SyncedAtAnnotation)
	}
}

func TestReconcileLeavesUpToDateCopyAlone(t *testing.T) {
	var writes int
	countWrites := &interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			writes++
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			writes++
			return c.Update(ctx, obj, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			writes++
			return c.Delete(ctx, obj, opts...)
		},
	}
	r, _ := newTestReconciler(t, countWrites,
		sharedSecret("regcred", "token-v1"),
		copyOf("regcred", "pr-1", "token-v1"),
		namespace("pr-1", true),
	)

	reconcileSecret(t, r, "regcred")

	if writes > 0 {
		t.Errorf("expected no writes, got %d", writes)
	}
}

func TestReconcileNeverOverwritesForeignSecret(t *testing.T) {
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "regcred", Namespace: "pr-1"},
		Data:       map[string][]byte{"token": []byte("mine")},
	}
	r, c := newTestReconciler(t, nil,
		sharedSecret("regcred", "token-v1"),
		foreign,
		namespace("pr-1", true),
	)

	reconcileSecret(t, r, "regcred")

	if got := mustGetSecret(t, c, "pr-1", "regcred"); string(got.Data["token"]) != "mine" {
		t.Errorf("foreign secret was overwritten: token = %q", got.Data["token"])
	}
}

func TestReconcilePrunesCopies(t *testing.T) {
	unshared := sharedSecret("regcred", "token-v1")
	unshared.Annotations = nil

	tests := []struct {
		name       string
		objs       []client.Object
		sourceKept bool
	}{
		{name: "source deleted", objs: []client.Object{namespace("pr-1", true)}},
		{name: "source no longer shared", objs: []client.Object{unshared, namespace("pr-1", true)}, sourceKept: true},
		{name: "namespace opted out", objs: []client.Object{sharedSecret("regcred", "token-v1"), namespace("pr-1", false)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := append(tt.objs, copyOf("regcred", "pr-1", "token-v1"))
			r, c := newTestReconciler(t, nil, objs...)

			reconcileSecret(t, r, "regcred")

			assertSecretGone(t, c, "pr-1", "regcred")
			if tt.sourceKept {
				mustGetSecret(t, c, sourceNS, "regcred")
			}
		})
	}
}

func TestSourceRequest(t *testing.T) {
	r := &Reconciler{SourceNamespace: sourceNS}
	unshared := sharedSecret("regcred", "token-v1")
	unshared.Annotations = nil
	unrelated := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "pr-1"}}

	tests := []struct {
		name string
		obj  client.Object
		want bool
	}{
		{name: "shared secret", obj: sharedSecret("regcred", "token-v1"), want: true},
		{name: "source lost its annotation", obj: unshared, want: true},
		{name: "copy", obj: copyOf("regcred", "pr-1", "token-v1"), want: true},
		{name: "unrelated secret", obj: unrelated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.sourceRequest(t.Context(), tt.obj)
			if !tt.want {
				if len(got) != 0 {
					t.Errorf("got %v, want no requests", got)
				}
				return
			}
			want := types.NamespacedName{Namespace: sourceNS, Name: tt.obj.GetName()}
			if len(got) != 1 || got[0].NamespacedName != want {
				t.Errorf("got %v, want one request for %s", got, want)
			}
		})
	}
}

func TestOptInChanged(t *testing.T) {
	p := optInChanged()
	tests := []struct {
		name     string
		old, new *corev1.Namespace
		want     bool
	}{
		{name: "opted in", old: namespace("pr-1", false), new: namespace("pr-1", true), want: true},
		{name: "opted out", old: namespace("pr-1", true), new: namespace("pr-1", false), want: true},
		{name: "unrelated change", old: namespace("pr-1", true), new: withAnnotation(namespace("pr-1", true)), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}); got != tt.want {
				t.Errorf("Update() = %v, want %v", got, tt.want)
			}
		})
	}
	if !p.Create(event.CreateEvent{Object: namespace("pr-1", true)}) {
		t.Error("Create() of an opted-in namespace = false, want true")
	}
	if p.Create(event.CreateEvent{Object: namespace("pr-1", false)}) {
		t.Error("Create() of a namespace that did not opt in = true, want false")
	}
}

func newTestReconciler(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	c := b.Build()
	return &Reconciler{Client: c, SourceNamespace: sourceNS}, c
}

func reconcileSecret(t *testing.T, r *Reconciler, name string) {
	t.Helper()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: sourceNS, Name: name}}
	if _, err := r.Reconcile(t.Context(), req); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
}

const sourceNS = "preview-secrets"

func sharedSecret(name, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   sourceNS,
			Annotations: map[string]string{SyncAnnotation: "true"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"token": []byte(token)},
	}
}

func copyOf(name, namespace, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{SourceLabel: sourceNS},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"token": []byte(token)},
	}
}

func namespace(name string, optIn bool) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if optIn {
		ns.Labels = map[string]string{InjectLabel: "true"}
	}
	return ns
}

func terminating(ns *corev1.Namespace) *corev1.Namespace {
	ns.Status.Phase = corev1.NamespaceTerminating
	return ns
}

func withAnnotation(ns *corev1.Namespace) *corev1.Namespace {
	ns.Annotations = map[string]string{"note": "changed"}
	return ns
}

func mustGetSecret(t *testing.T, c client.Client, namespace, name string) *corev1.Secret {
	t.Helper()
	var secret corev1.Secret
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &secret); err != nil {
		t.Fatalf("getting secret %s/%s: %v", namespace, name, err)
	}
	return &secret
}

func assertSecretGone(t *testing.T, c client.Client, namespace, name string) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &secret)
	if !apierrors.IsNotFound(err) {
		t.Errorf("secret %s/%s: expected not found, got err=%v", namespace, name, err)
	}
}
