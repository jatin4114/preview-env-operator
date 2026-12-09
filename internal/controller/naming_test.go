package controller

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

func TestHostName(t *testing.T) {
	env := func(namespace, name string) *previewv1alpha1.PreviewEnvironment {
		return &previewv1alpha1.PreviewEnvironment{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	}

	if got, want := hostName(env("team-a", "pr-42"), "localtest.me"), "pr-42-team-a.localtest.me"; got != want {
		t.Errorf("hostName() = %q, want %q", got, want)
	}

	if hostName(env("team-a", "pr-42"), "x") == hostName(env("team-b", "pr-42"), "x") {
		t.Error("same name in different namespaces got the same host")
	}

	long := strings.Repeat("a", 60)
	a := hostName(env("team-a", long), "localtest.me")
	b := hostName(env("team-b", long), "localtest.me")
	if a == b {
		t.Errorf("long names collided: %q", a)
	}
	for _, host := range []string{a, b} {
		if errs := validation.IsDNS1123Subdomain(host); len(errs) > 0 {
			t.Errorf("hostName() = %q is not a valid host: %v", host, errs)
		}
		if label, _, _ := strings.Cut(host, "."); len(label) > validation.DNS1123LabelMaxLength {
			t.Errorf("first label of %q is %d chars, longer than a DNS label allows", host, len(label))
		}
	}
}
