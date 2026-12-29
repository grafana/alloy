package snmp_exporter

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/grafana/alloy/internal/util"
	"github.com/prometheus/snmp_exporter/collector"
	snmp_config "github.com/prometheus/snmp_exporter/config"
)

const (
	namespace = "snmp"
)

type snmpHandler struct {
	cfg     *Config
	snmpCfg *snmp_config.Config
	log     *slog.Logger
}

func Handler(w http.ResponseWriter, r *http.Request, logger *slog.Logger, snmpCfg *snmp_config.Config,
	targets []SNMPTarget, wParams map[string]snmp_config.WalkParams, concurrency int) {

	query := r.URL.Query()

	snmpTargets := make(map[string]SNMPTarget)
	for _, target := range targets {
		snmpTargets[target.Name] = target
	}

	var target string
	targetName := query.Get("target")
	if len(query["target"]) != 1 || targetName == "" {
		http.Error(w, "'target' parameter must be specified once", http.StatusBadRequest)
		return
	}

	t, ok := snmpTargets[targetName]
	if ok {
		target = t.Target
	} else {
		target = targetName
	}

	moduleParam := query.Get("module")
	if len(query["module"]) > 1 {
		http.Error(w, "'module' parameter must only be specified once", http.StatusBadRequest)
		return
	}
	if moduleParam == "" {
		moduleParam = "if_mib"
	}

	authName := query.Get("auth")
	if len(query["auth"]) > 1 {
		http.Error(w, "'auth' parameter must only be specified once", http.StatusBadRequest)
		return
	}
	if authName == "" {
		authName = "public_v2"
	}

	snmpContext := query.Get("snmp_context")
	if len(query["snmp_context"]) > 1 {
		http.Error(w, "'snmp_context' parameter must only be specified once", http.StatusBadRequest)
		return
	}

	walkParams := query.Get("walk_params")
	if len(query["walk_params"]) > 1 {
		http.Error(w, "'walk_params' parameter must only be specified once", http.StatusBadRequest)
		return
	}

	var nmodules []*collector.NamedModule
	for _, moduleName := range strings.Split(moduleParam, ",") {
		sharedModule, ok := (*snmpCfg).Modules[moduleName]
		if !ok {
			http.Error(w, fmt.Sprintf("Unknown module '%s'", moduleName), http.StatusBadRequest)
			return
		}
		// Copy so walk params only apply to this scrape, not every later scrape of the module.
		module := *sharedModule

		// override module connection details with custom walk params if provided
		if walkParams != "" {
			if wp, ok := wParams[walkParams]; ok {
				module.WalkParams = overrideWalkParams(module.WalkParams, wp)
			} else {
				http.Error(w, fmt.Sprintf("Unknown walk_params '%s'", walkParams), http.StatusBadRequest)
				return
			}
		}
		nmodules = append(nmodules, collector.NewNamedModule(moduleName, &module))
	}
	if walkParams != "" {
		logger = logger.With("module_param", moduleParam, "target", target, "walk_params", walkParams)
	} else {
		logger = logger.With("module_param", moduleParam, "target", target)
	}

	auth, ok := (*snmpCfg).Auths[authName]
	if !ok {
		http.Error(w, fmt.Sprintf("Unknown auth '%s'", authName), http.StatusBadRequest)
		return
	}

	logger.Debug("Starting scrape")

	start := time.Now()
	registry := prometheus.NewRegistry()
	c := collector.New(r.Context(), target, authName, snmpContext, auth, nmodules, logger, NewSNMPMetrics(registry), concurrency, false)
	registry.MustRegister(c)
	// Delegate http serving to Prometheus client library, which will call collector.Collect.
	h := util.PromHTTPHandlerFor(registry, logger, promhttp.HandlerOpts{})
	h.ServeHTTP(w, r)
	duration := time.Since(start).Seconds()
	logger.Debug("Finished scrape", "duration_seconds", duration)
}

// overrideWalkParams applies the settings a walk_param profile sets. Unset settings keep the module's value.
func overrideWalkParams(module, wp snmp_config.WalkParams) snmp_config.WalkParams {
	if wp.MaxRepetitions != 0 {
		module.MaxRepetitions = wp.MaxRepetitions
	}
	if wp.Retries != nil {
		module.Retries = wp.Retries
	}
	if wp.Timeout != 0 {
		module.Timeout = wp.Timeout
	}
	if wp.UseUnconnectedUDPSocket {
		module.UseUnconnectedUDPSocket = true
	}
	return module
}

func (sh snmpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	Handler(w, r, sh.log, sh.snmpCfg, sh.cfg.SnmpTargets, sh.cfg.WalkParams, sh.cfg.SnmpConcurrency)
}
