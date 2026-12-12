package controller

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// envtestBaseDomain is the ingress domain the envtest manager runs with.
const envtestBaseDomain = "preview.test"

// k8sClient talks to the envtest API server directly, without a cache, so
// tests always read what the server holds. It is nil when envtest is not
// available.
var k8sClient client.Client

// cachedClient reads through the manager's informer cache, the same client the
// reconciler uses.
var cachedClient client.Client

// TestMain starts a real kube-apiserver and etcd with the CRDs installed and
// runs the reconciler against them. Without KUBEBUILDER_ASSETS (see
// `make test`) only the unit tests run.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		os.Exit(m.Run())
	}

	stop, err := startEnvtest()
	if err != nil {
		fmt.Fprintln(os.Stderr, "starting envtest:", err)
		os.Exit(1)
	}
	code := m.Run()
	if err := stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stopping envtest:", err)
	}
	os.Exit(code)
}

func startEnvtest() (stop func() error, err error) {
	ctrl.SetLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(os.Stderr)))
	SetDefaultEventuallyTimeout(10 * time.Second)
	SetDefaultEventuallyPollingInterval(100 * time.Millisecond)

	testEnv := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := testEnv.Start()
	if err != nil {
		return nil, err
	}

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := previewv1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		return nil, err
	}
	if err := (&PreviewEnvironmentReconciler{
		Client:            mgr.GetClient(),
		Scheme:            scheme,
		IngressBaseDomain: envtestBaseDomain,
	}).SetupWithManager(mgr); err != nil {
		return nil, err
	}

	if k8sClient, err = client.New(cfg, client.Options{Scheme: scheme}); err != nil {
		return nil, err
	}
	cachedClient = mgr.GetClient()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()

	return func() error {
		cancel()
		if err := <-done; err != nil {
			return err
		}
		return testEnv.Stop()
	}, nil
}

// requireEnvtest skips t when no API server is running.
func requireEnvtest(t *testing.T) {
	t.Helper()
	if k8sClient == nil {
		t.Skip("KUBEBUILDER_ASSETS not set; run `make test` to start envtest")
	}
}
