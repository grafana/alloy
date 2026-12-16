package cloudwatch_exporter

import (
	"context"
	"log/slog"
	"net/http"

	yaceClients "github.com/prometheus-community/yet-another-cloudwatch-exporter/pkg/clients"
	yaceConfig "github.com/prometheus-community/yet-another-cloudwatch-exporter/pkg/config"
	yaceMetrics "github.com/prometheus-community/yet-another-cloudwatch-exporter/pkg/metrics"
	yaceModel "github.com/prometheus-community/yet-another-cloudwatch-exporter/pkg/model"
	"github.com/prometheus-community/yet-another-cloudwatch-exporter/pkg/promutil"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/grafana/alloy/internal/util"

	"github.com/grafana/alloy/internal/static/integrations/config"
)

type cachingFactory interface {
	yaceClients.Factory
	Refresh()
	Clear()
}

var _ cachingFactory = &yaceClients.CachingFactory{}

// yaceScraper is one exporter instance's YACE clients, scraper, and self-metrics.
type yaceScraper struct {
	logger               *slog.Logger
	cachingClientFactory cachingFactory
	scraper              *yaceMetrics.Scraper
	scrapeMetrics        *promutil.ScrapeMetrics
}

func newYACEScraper(logger *slog.Logger, conf yaceModel.JobsConfig, fipsEnabled, labelsSnakeCase bool) (*yaceScraper, error) {
	cfg := yaceConfig.DefaultConfig()
	cfg.MetricsPerQuery = metricsPerQuery
	cfg.LabelsSnakeCase = labelsSnakeCase
	cfg.TaggingAPIConcurrency = tagConcurrency
	cfg.CloudwatchConcurrency.SingleLimit = cloudWatchConcurrency
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	// Not registered anywhere: each scrape adds these collectors to that scrape's registry, so the
	// yace_* counters stay per instance instead of shared process-wide.
	scrapeMetrics := promutil.NewScrapeMetrics(nil)

	factory, err := yaceClients.NewFactory(logger, scrapeMetrics, conf, fipsEnabled)
	if err != nil {
		return nil, err
	}
	scraper, err := yaceMetrics.NewScraper(logger, scrapeMetrics, cfg, conf, factory)
	if err != nil {
		return nil, err
	}

	return &yaceScraper{
		logger:               logger,
		cachingClientFactory: factory,
		scraper:              scraper,
		scrapeMetrics:        scrapeMetrics,
	}, nil
}

// scrape runs one YACE scrape. The returned registry always holds the self-metrics, even when err is set.
func (s *yaceScraper) scrape(ctx context.Context) (*prometheus.Registry, error) {
	s.logger.Debug("Running collect in cloudwatch_exporter")

	// since we have called refresh, we have loaded all the credentials
	// into the clients and it is now safe to call concurrently. Defer the
	// clearing, so we always clear credentials before the next scrape
	s.cachingClientFactory.Refresh()
	defer s.cachingClientFactory.Clear()

	reg := prometheus.NewRegistry()
	for _, c := range s.scrapeMetrics.Collectors() {
		if err := reg.Register(c); err != nil {
			s.logger.Debug("Could not register cloudwatch api metric", "err", err)
		}
	}

	metrics, err := s.scraper.Scrape(ctx)
	if err != nil {
		return reg, err
	}
	if err := reg.Register(promutil.NewPrometheusCollector(metrics)); err != nil {
		return reg, err
	}
	return reg, nil
}

// exporter wraps YACE entrypoint around an Integration implementation
type exporter struct {
	*yaceScraper
	name string
}

// NewCloudwatchExporter creates a new YACE wrapper, that implements Integration
func NewCloudwatchExporter(name string, logger *slog.Logger, conf yaceModel.JobsConfig, fipsEnabled, labelsSnakeCase bool) (*exporter, error) {
	s, err := newYACEScraper(logger, conf, fipsEnabled, labelsSnakeCase)
	if err != nil {
		return nil, err
	}
	return &exporter{yaceScraper: s, name: name}, nil
}

func (e *exporter) MetricsHandler() (http.Handler, error) {
	// Wrapping in a handler so in every execution, a new registry is created and yace's entrypoint called
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reg, err := e.scrape(context.Background())
		if err != nil {
			e.logger.Error("Error collecting cloudwatch metrics", "err", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		util.PromHTTPHandlerFor(reg, e.logger, promhttp.HandlerOpts{}).ServeHTTP(w, req)
	})
	return h, nil
}

func (e *exporter) ScrapeConfigs() []config.ScrapeConfig {
	return []config.ScrapeConfig{{
		JobName:     e.name,
		MetricsPath: "/metrics",
	}}
}

func (e *exporter) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
