package secretsync

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const sourceNS = "preview-secrets"

func TestSyncCopiesIntoOptedInNamespaces(t *testing.T) {
	c, client := newTestController(t,
		sharedSecret("regcred", "token-v1"),
		namespace(sourceNS, true),
		namespace("pr-1", true),
		namespace("pr-2", true),
		namespace("other", false),
		terminating(namespace("pr-old", true)),
	)

	if err := c.sync(t.Context(), "regcred"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	for _, ns := range []string{"pr-1", "pr-2"} {
		got := getSecret(t, client, ns, "regcred")
		if string(got.Data["token"]) != "token-v1" {
			t.Errorf("%s: token = %q, want %q", ns, got.Data["token"], "token-v1")
		}
		if got.Labels[SourceLabel] != sourceNS {
			t.Errorf("%s: %s label = %q, want %q", ns, SourceLabel, got.Labels[SourceLabel], sourceNS)
		}
		if got.Annotations[SyncAnnotation] != "" {
			t.Errorf("%s: copy carries the %s annotation, so it would be shared again", ns, SyncAnnotation)
		}
	}
	for _, ns := range []string{"other", "pr-old"} {
		assertNoSecret(t, client, ns, "regcred")
	}
}

func TestSyncUpdatesDriftedCopy(t *testing.T) {
	c, client := newTestController(t,
		sharedSecret("regcred", "token-v2"),
		copyOf("regcred", "pr-1", "token-v1"),
		namespace("pr-1", true),
	)

	if err := c.sync(t.Context(), "regcred"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	got := getSecret(t, client, "pr-1", "regcred")
	if string(got.Data["token"]) != "token-v2" {
		t.Errorf("token = %q, want %q", got.Data["token"], "token-v2")
	}
	if got.Annotations[SyncedAtAnnotation] == "" {
		t.Errorf("%s annotation not set after update", SyncedAtAnnotation)
	}
}

func TestSyncLeavesUpToDateCopyAlone(t *testing.T) {
	c, client := newTestController(t,
		sharedSecret("regcred", "token-v1"),
		copyOf("regcred", "pr-1", "token-v1"),
		namespace("pr-1", true),
	)

	if err := c.sync(t.Context(), "regcred"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	if writes := writeActions(client); len(writes) > 0 {
		t.Errorf("expected no writes, got %v", writes)
	}
}

func TestSyncNeverOverwritesForeignSecret(t *testing.T) {
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "regcred", Namespace: "pr-1"},
		Data:       map[string][]byte{"token": []byte("mine")},
	}
	c, client := newTestController(t,
		sharedSecret("regcred", "token-v1"),
		foreign,
		namespace("pr-1", true),
	)

	if err := c.sync(t.Context(), "regcred"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	if got := getSecret(t, client, "pr-1", "regcred"); string(got.Data["token"]) != "mine" {
		t.Errorf("foreign secret was overwritten: token = %q", got.Data["token"])
	}
}

func TestSyncPrunesCopies(t *testing.T) {
	unshared := sharedSecret("regcred", "token-v1")
	unshared.Annotations = nil

	tests := []struct {
		name string
		objs []runtime.Object
		// sourceKept is set when the source itself must survive the prune.
		sourceKept bool
	}{
		{
			name: "source deleted",
			objs: []runtime.Object{namespace("pr-1", true)},
		},
		{
			name:       "source no longer shared",
			objs:       []runtime.Object{unshared, namespace("pr-1", true)},
			sourceKept: true,
		},
		{
			name: "namespace opted out",
			objs: []runtime.Object{sharedSecret("regcred", "token-v1"), namespace("pr-1", false)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := append(tt.objs, copyOf("regcred", "pr-1", "token-v1"))
			c, client := newTestController(t, objs...)

			if err := c.sync(t.Context(), "regcred"); err != nil {
				t.Fatalf("sync: %v", err)
			}

			assertNoSecret(t, client, "pr-1", "regcred")
			if tt.sourceKept {
				getSecret(t, client, sourceNS, "regcred")
			}
		})
	}
}

func TestSecretUpdatedFiltersEvents(t *testing.T) {
	shared := sharedSecret("regcred", "token-v1")
	unrelated := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "pr-1", ResourceVersion: "1"}}
	unshared := shared.DeepCopy()
	unshared.Annotations = nil
	unshared.ResourceVersion = "2"

	tests := []struct {
		name     string
		old, new *corev1.Secret
		want     int
	}{
		{name: "relist of unchanged shared secret", old: shared, new: shared, want: 0},
		{name: "unrelated secret", old: unrelated, new: withVersion(unrelated, "2"), want: 0},
		{name: "shared secret changed", old: shared, new: withVersion(shared, "2"), want: 1},
		{name: "annotation removed", old: shared, new: unshared, want: 1},
		{name: "copy edited by hand", old: copyOf("regcred", "pr-1", "a"), new: withVersion(copyOf("regcred", "pr-1", "b"), "2"), want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestController(t)
			c.secretUpdated(tt.old, tt.new)
			if got := c.queue.Len(); got != tt.want {
				t.Errorf("queue length = %d, want %d", got, tt.want)
			}
		})
	}
}

// newTestController returns a Controller backed by a fake clientset holding
// objs, with its informer caches already synced.
func newTestController(t *testing.T, objs ...runtime.Object) (*Controller, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset(objs...)
	c, err := NewController(client, sourceNS)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	t.Cleanup(func() {
		c.queue.ShutDown()
		c.factory.Shutdown()
	})

	c.factory.StartWithContext(t.Context())
	if err := c.factory.WaitForCacheSyncWithContext(t.Context()).AsError(); err != nil {
		t.Fatalf("waiting for caches: %v", err)
	}
	// Informer start-up adds the seeded objects to the queue; tests start empty.
	for c.queue.Len() > 0 {
		name, _ := c.queue.Get()
		c.queue.Forget(name)
		c.queue.Done(name)
	}
	client.ClearActions()
	return c, client
}

func sharedSecret(name, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       sourceNS,
			Annotations:     map[string]string{SyncAnnotation: "true"},
			ResourceVersion: "1",
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"token": []byte(token)},
	}
}

func copyOf(name, namespace, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       namespace,
			Labels:          map[string]string{SourceLabel: sourceNS},
			ResourceVersion: "1",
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

func withVersion(secret *corev1.Secret, version string) *corev1.Secret {
	s := secret.DeepCopy()
	s.ResourceVersion = version
	return s
}

func getSecret(t *testing.T, client *fake.Clientset, namespace, name string) *corev1.Secret {
	t.Helper()
	secret, err := client.CoreV1().Secrets(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("getting secret %s/%s: %v", namespace, name, err)
	}
	return secret
}

func assertNoSecret(t *testing.T, client *fake.Clientset, namespace, name string) {
	t.Helper()
	_, err := client.CoreV1().Secrets(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		t.Errorf("secret %s/%s: expected not found, got err=%v", namespace, name, err)
	}
}

// writeActions returns the create, update and delete calls made on client.
func writeActions(client *fake.Clientset) []k8stesting.Action {
	var writes []k8stesting.Action
	for _, a := range client.Actions() {
		switch a.GetVerb() {
		case "create", "update", "patch", "delete":
			writes = append(writes, a)
		}
	}
	return writes
}
