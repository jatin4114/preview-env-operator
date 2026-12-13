package controller

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	previewv1alpha1 "github.com/jatin4114/preview-env-operator/api/v1alpha1"
)

// expiredTotal counts environments removed because their TTL ran out.
var expiredTotal = prometheus.NewCounter(prometheus.CounterOpts{
	Name: "preview_environments_expired_total",
	Help: "Preview environments deleted because their TTL ran out.",
})

func init() {
	metrics.Registry.MustRegister(expiredTotal)
}

var environmentsDesc = prometheus.NewDesc(
	"preview_environments",
	"Preview environments that currently exist, by phase.",
	[]string{"phase"}, nil,
)

// environmentCollector counts environments when it is scraped. A gauge kept up
// to date by the reconciler would drift: it starts from zero after a restart,
// and a deleted object gives no reliable last chance to decrement it.
type environmentCollector struct {
	reader client.Reader
}

// NewEnvironmentCollector returns a collector that reports how many preview
// environments reader can see in each phase. Pass the manager's cached client
// so that a scrape does not reach the API server.
func NewEnvironmentCollector(reader client.Reader) prometheus.Collector {
	return &environmentCollector{reader: reader}
}

// Describe implements prometheus.Collector.
func (c *environmentCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- environmentsDesc
}

// Collect implements prometheus.Collector.
func (c *environmentCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var envs previewv1alpha1.PreviewEnvironmentList
	if err := c.reader.List(ctx, &envs); err != nil {
		// Leave the gauge out rather than report zero or fail the whole
		// scrape, which would take the controller-runtime metrics with it.
		ctrllog.Log.WithName("metrics").Error(err, "listing preview environments")
		return
	}

	// Every phase is reported, so a series drops to zero instead of vanishing.
	counts := map[previewv1alpha1.Phase]int{
		previewv1alpha1.PhasePending:  0,
		previewv1alpha1.PhaseReady:    0,
		previewv1alpha1.PhaseFailed:   0,
		previewv1alpha1.PhaseExpired:  0,
		previewv1alpha1.PhaseDeleting: 0,
	}
	for i := range envs.Items {
		phase := envs.Items[i].Status.Phase
		if phase == "" {
			// Not reconciled yet.
			phase = previewv1alpha1.PhasePending
		}
		counts[phase]++
	}
	for phase, n := range counts {
		ch <- prometheus.MustNewConstMetric(environmentsDesc, prometheus.GaugeValue, float64(n), string(phase))
	}
}
