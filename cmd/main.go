package main

import (
	"flag"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
	"github.com/jatin4114/preview-env-operator/internal/controller"
	"github.com/jatin4114/preview-env-operator/internal/secretsync"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(previewv1alpha1.AddToScheme(scheme))
}

func main() {
	var (
		metricsAddr          string
		probeAddr            string
		enableLeaderElection bool
		secretNamespace      string
		ingressBaseDomain    string
		ingressClassName     string
	)
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metrics endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election so only one manager is active at a time.")
	flag.StringVar(&secretNamespace, "secret-source-namespace", "preview-secrets",
		"The namespace holding the Secrets that are shared with preview environments.")
	flag.StringVar(&ingressBaseDomain, "ingress-base-domain", "localtest.me",
		"The domain preview environments are served under. Empty disables Ingress creation.")
	flag.StringVar(&ingressClassName, "ingress-class", "",
		"The IngressClass for preview Ingresses. Empty uses the cluster default.")

	opts := zap.Options{Development: true}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "preview-env-operator.jatin4114.github.io",
	})
	if err != nil {
		setupLog.Error(err, "unable to create manager")
		os.Exit(1)
	}

	if err := (&controller.PreviewEnvironmentReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		IngressBaseDomain: ingressBaseDomain,
		IngressClassName:  ingressClassName,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "PreviewEnvironment")
		os.Exit(1)
	}

	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		setupLog.Error(err, "unable to create clientset")
		os.Exit(1)
	}
	secretSync, err := secretsync.NewController(clientset, secretNamespace)
	if err != nil {
		setupLog.Error(err, "unable to create secret sync controller")
		os.Exit(1)
	}
	if err := mgr.Add(secretSync); err != nil {
		setupLog.Error(err, "unable to add secret sync controller")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
