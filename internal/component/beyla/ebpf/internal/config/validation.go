package config

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Samplers that take a ratio arg — a semantic rule the schema enum can't express.
// The accepted name set lives in validation_enums.go (samplerNameValues).
const (
	SamplerTraceIDRatio            = "traceidratio"
	SamplerParentBasedTraceIDRatio = "parentbased_traceidratio"
)

// Validate validates the SamplerConfig
func (args SamplerConfig) Validate() error {
	if args.Name == "" {
		return nil // Empty name is valid, will use default
	}

	if !validSamplerName(args.Name) {
		return fmt.Errorf("invalid sampler name %q. Valid values are: %s", args.Name, strings.Join(samplerNameValues, ", "))
	}

	// Validate arg for ratio-based samplers
	if args.Name == SamplerTraceIDRatio || args.Name == SamplerParentBasedTraceIDRatio {
		if args.Arg == "" {
			return fmt.Errorf("sampler %q requires an arg parameter with a ratio value between 0 and 1", args.Name)
		}

		ratio, err := strconv.ParseFloat(args.Arg, 64)
		if err != nil {
			return fmt.Errorf("invalid arg %q for sampler %q: must be a valid decimal number", args.Arg, args.Name)
		}

		if !(ratio >= 0 && ratio <= 1) {
			return fmt.Errorf("invalid arg %q for sampler %q: ratio must be between 0 and 1 (inclusive)", args.Arg, args.Name)
		}
	}

	return nil
}

// hasNetworkFeature checks if network feature is enabled in metrics. "*" and "all"
// enable every feature family, network included.
func (args Metrics) hasNetworkFeature() bool {
	for _, feature := range args.Features {
		switch feature {
		case "network", "*", "all":
			return true
		}
	}
	return false
}

// hasAppFeature checks if any application feature is enabled in metrics. "*" and
// "all" enable every feature family, application included.
func (args Metrics) hasAppFeature() bool {
	for _, feature := range args.Features {
		switch feature {
		case "application", "application_red", "application_sizes", "application_host", "application_span", "application_service_graph",
			"application_process", "application_service_graph_connection_info", "application_span_otel", "application_span_sizes", "*", "all":
			return true
		}
	}
	return false
}

// Validate validates the Metrics configuration
func (args Metrics) Validate() error {
	for _, instrumentation := range args.Instrumentations {
		if !validInstrumentation(instrumentation) {
			return fmt.Errorf("metrics.instrumentations: invalid value %q", instrumentation)
		}
	}

	for _, feature := range args.Features {
		if !validMetricFeature(feature) {
			return fmt.Errorf("metrics.features: invalid value %q", feature)
		}
	}
	if slices.Contains(args.Features, "application_sizes") &&
		!slices.Contains(args.Features, "application_red") &&
		!slices.Contains(args.Features, "application") &&
		!slices.Contains(args.Features, "*") && !slices.Contains(args.Features, "all") {

		return fmt.Errorf("metrics.features: application_sizes requires application or application_red in the same features list")
	}
	return nil
}

// Validate validates the name resolution settings. Zero values are omitted so
// Beyla uses its defaults.
func (args NameResolver) Validate() error {
	for _, source := range args.Sources {
		if !slices.Contains(nameResolverSourceValues, source) {
			return fmt.Errorf("name_resolver.sources: invalid value %q", source)
		}
	}
	if args.CacheLen < 0 {
		return fmt.Errorf("name_resolver.cache_len must be greater than 0 when set")
	}
	if args.CacheExpiry < 0 {
		return fmt.Errorf("name_resolver.cache_expiry must be greater than 0 when set")
	}
	if args.ECS.RefreshInterval < 0 {
		return fmt.Errorf("name_resolver.ecs.refresh_interval must be greater than 0 when set")
	}
	return nil
}

// Validate validates the cloud metadata settings. Zero values are omitted so Beyla
// uses its defaults.
func (args CloudMetadata) Validate() error {
	if args.RefreshInterval < 0 {
		return fmt.Errorf("cloud_metadata.refresh_interval must be greater than 0 when set")
	}
	if args.Route53.RefreshInterval < 0 {
		return fmt.Errorf("cloud_metadata.route53.refresh_interval must be greater than 0 when set")
	}
	for i, id := range args.Route53.HostedZoneIDs {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(id), "/hostedzone/")) == "" {
			return fmt.Errorf("cloud_metadata.route53.hosted_zone_ids[%d] must not be blank", i)
		}
	}
	return nil
}

// Beyla's peer metadata size defaults, used to compare limits when only one is set.
const (
	peerMetadataDefaultMaxResponseBytes = 1 << 20
	peerMetadataDefaultMaxCacheBytes    = 64 << 20
)

// Validate checks the peer metadata settings with the rules Beyla applies at startup,
// so a mistake fails here instead of crash-looping Beyla. Like Beyla, it only checks
// enabled settings. Zero values are omitted so Beyla uses its defaults.
func (args PeerMetadata) Validate() error {
	if !args.Enabled {
		return nil
	}

	switch args.Mode {
	case "", "peer":
		if args.TLS.Enabled && (args.TLS.CertFile == "" || args.TLS.KeyFile == "") {
			return fmt.Errorf("peer_metadata.tls requires cert_file and key_file")
		}
	case "central":
		host, port, addrErr := net.SplitHostPort(args.Central.Address)
		portNumber, portErr := strconv.Atoi(port)
		if addrErr != nil || host == "" || portErr != nil || portNumber < 1 || portNumber > 65535 {
			return fmt.Errorf("peer_metadata.central.address must specify a host and a port between 1 and 65535 in central mode")
		}
	default:
		return fmt.Errorf("peer_metadata.mode: invalid value %q. Valid values are: peer, central", args.Mode)
	}

	if args.Port < 0 || args.Port > 65535 {
		return fmt.Errorf("peer_metadata.port must be between 1 and 65535 when set")
	}
	if args.ListenAddress != "" {
		if _, err := netip.ParseAddr(args.ListenAddress); err != nil {
			return fmt.Errorf("peer_metadata.listen_address must be an IP address: %w", err)
		}
	}
	for i, cidr := range args.PeerCIDRs {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return fmt.Errorf("peer_metadata.peer_cidrs[%d]: %w", i, err)
		}
	}

	for _, d := range []struct {
		name  string
		value time.Duration
	}{
		{"refresh_interval", args.RefreshInterval},
		{"caller_ttl", args.CallerTTL},
		{"cache_ttl", args.CacheTTL},
		{"request_timeout", args.RequestTimeout},
	} {
		if d.value < 0 || (d.value > 0 && d.value < time.Millisecond) {
			return fmt.Errorf("peer_metadata.%s must be at least 1ms when set", d.name)
		}
	}
	for _, n := range []struct {
		name  string
		value int
	}{
		{"max_peers", args.MaxPeers},
		{"max_concurrent", args.MaxConcurrent},
		{"max_caller_entries", args.MaxCallerEntries},
		{"max_response_bytes", args.MaxResponseBytes},
		{"max_cache_bytes", args.MaxCacheBytes},
	} {
		if n.value < 0 {
			return fmt.Errorf("peer_metadata.%s must be greater than 0 when set", n.name)
		}
	}

	maxResponseBytes, maxCacheBytes := args.MaxResponseBytes, args.MaxCacheBytes
	if maxResponseBytes == 0 {
		maxResponseBytes = peerMetadataDefaultMaxResponseBytes
	}
	if maxCacheBytes == 0 {
		maxCacheBytes = peerMetadataDefaultMaxCacheBytes
	}
	if maxCacheBytes < maxResponseBytes {
		return fmt.Errorf("peer_metadata.max_cache_bytes (%d) must be at least max_response_bytes (%d)", maxCacheBytes, maxResponseBytes)
	}

	if strings.ContainsAny(string(args.Token), "\r\n") {
		return fmt.Errorf("peer_metadata.token must not contain newlines")
	}
	if args.Token != "" && !args.TLS.Enabled {
		return fmt.Errorf("peer_metadata.token requires peer_metadata.tls.enabled, so the token isn't sent in clear text")
	}
	return nil
}

// Validate validates the .NET runtime collection settings.
func (args DotnetRuntimeMetrics) Validate() error {
	if args.SamplingInterval < 0 {
		return fmt.Errorf("dotnet_runtime_metrics.sampling_interval must be greater than 0 when set")
	}
	if args.Timeout < 0 {
		return fmt.Errorf("dotnet_runtime_metrics.timeout must be greater than 0 when set")
	}
	return nil
}

// Validate validates the Services configuration
func (args Services) Validate() error {
	for i, svc := range args {
		if svc.ServiceName != nil && *svc.ServiceName == "" {
			return fmt.Errorf("service entry [%d] requires a nonempty service_name pattern", i)
		}
		if svc.ServiceNamespace != nil && *svc.ServiceNamespace == "" {
			return fmt.Errorf("service entry [%d] requires a nonempty service_namespace pattern", i)
		}
		if !svc.hasSelector() {
			return fmt.Errorf("discovery.services[%d] must define at least one of: open_ports, exe_path, cmd_args, service_name, service_namespace, or kubernetes configuration", i)
		}
	}
	return nil
}

// hasSelector reports whether svc sets any process selection criteria.
func (svc Service) hasSelector() bool {
	hasKubernetes := svc.Kubernetes.Namespace != "" ||
		svc.Kubernetes.ContainerName != "" ||
		svc.Kubernetes.CronJobName != "" ||
		svc.Kubernetes.JobName != "" ||
		svc.Kubernetes.PodName != "" ||
		svc.Kubernetes.DeploymentName != "" ||
		svc.Kubernetes.ReplicaSetName != "" ||
		svc.Kubernetes.StatefulSetName != "" ||
		svc.Kubernetes.DaemonSetName != "" ||
		svc.Kubernetes.OwnerName != "" ||
		len(svc.Kubernetes.PodLabels) > 0 || len(svc.Kubernetes.PodAnnotations) > 0

	return svc.OpenPorts != "" || svc.Path != "" || svc.CmdArgs != "" || svc.Languages != "" ||
		svc.ContainerName != "" || len(svc.TargetPIDs) > 0 || svc.hasServiceIdentity() || hasKubernetes
}

func (svc Service) hasServiceIdentity() bool {
	return svc.ServiceName != nil || svc.ServiceNamespace != nil
}

// rejectServiceIdentity checks contexts where Beyla cannot resolve service identity.
func (args Services) rejectServiceIdentity(section string) error {
	for i, svc := range args {
		if svc.hasServiceIdentity() {
			return fmt.Errorf("%s[%d]: service_name and service_namespace require a discovery instrumentation rule", section, i)
		}
	}
	return nil
}

// Validate validates the survey selectors. Unlike Services, socket_apps alone is
// valid selection criteria: it selects any process that uses sockets.
func (args SurveyServices) Validate() error {
	for i, svc := range args {
		if svc.Service.hasServiceIdentity() {
			return fmt.Errorf("discovery.survey[%d]: service_name and service_namespace require a discovery instrumentation rule", i)
		}
		if svc.SocketApps.NonRoot && !svc.SocketApps.Enabled {
			return fmt.Errorf("discovery.survey[%d]: socket_apps.non_root requires socket_apps.enabled to be true", i)
		}
		if !svc.Service.hasSelector() && !svc.SocketApps.Enabled {
			return fmt.Errorf("discovery.survey[%d] must define at least one of: open_ports, exe_path, cmd_args, kubernetes configuration, or socket_apps", i)
		}
	}
	return nil
}

// Validate validates the Arguments configuration. When configs is set, the
// rules that depend on the whole configuration are skipped here and run on the
// merged result instead (see Effective).
func (args *Arguments) Validate() error {
	return args.validate(len(args.Configs) == 0)
}

// validate validates the Arguments configuration. The rules that depend on
// several sections, or on the output block, only apply to a complete
// configuration, so complete is false for a fragment and for an inline block
// that is merged with fragments later.
func (args *Arguments) validate(complete bool) error {
	exceptionsEnabled := args.Config.Exceptions.enabled(false)
	if complete && exceptionsEnabled && (args.Output == nil || len(args.Output.Logs) == 0) {
		return fmt.Errorf("exceptions require output.logs")
	}

	hasAppFeature := args.Config.Metrics.hasAppFeature()

	if args.Config.TracePrinter == "" {
		// Don't inject the default into a fragment, or it would override an
		// explicit value from an earlier fragment when merged.
		if complete {
			args.Config.TracePrinter = "disabled"
		}
	} else if !validTracePrinter(args.Config.TracePrinter) {
		return fmt.Errorf("trace_printer: invalid value %q. Valid values are: %s", args.Config.TracePrinter, strings.Join(tracePrinterValues, ", "))
	}

	if err := args.Config.Metrics.Validate(); err != nil {
		return err
	}

	if err := args.Config.Traces.Validate(); err != nil {
		return err
	}
	if err := args.Config.NameResolver.Validate(); err != nil {
		return err
	}
	if err := args.Config.CloudMetadata.Validate(); err != nil {
		return err
	}
	if err := args.Config.PeerMetadata.Validate(); err != nil {
		return err
	}
	if args.Config.NameResolver.ECS.RefreshInterval != 0 && args.Config.CloudMetadata.RefreshInterval != 0 {
		return fmt.Errorf("name_resolver.ecs.refresh_interval is deprecated and can't be combined with cloud_metadata.refresh_interval; set only cloud_metadata.refresh_interval")
	}
	if args.Config.Discovery.InstrumentAllLocal && (len(args.Config.Discovery.Instrument) > 0 || len(args.Config.Discovery.Services) > 0 ||
		args.Port != "" || args.ExecutableName != "") {

		return fmt.Errorf("discovery.instrument_all_local can't be combined with discovery.instrument, discovery.services, open_port, or executable_name")
	}
	if err := args.Config.Discovery.Survey.Validate(); err != nil {
		return fmt.Errorf("invalid survey configuration: %s", err.Error())
	}
	if err := args.Config.Injector.Instrument.rejectServiceIdentity("injector.instrument"); err != nil {
		return err
	}
	if err := args.Config.Injector.ExcludeInstrument.rejectServiceIdentity("injector.exclude_instrument"); err != nil {
		return err
	}
	if v := args.Config.Discovery.ProcessContextPollInterval; v != nil && *v < 0 {
		return fmt.Errorf("discovery.process_context_poll_interval must be greater than or equal to 0")
	}
	if err := args.Config.DotnetRuntimeMetrics.Validate(); err != nil {
		return err
	}
	if args.Config.EBPF.KafkaConsumerGroupCacheSize < 0 {
		return fmt.Errorf("ebpf.kafka_consumer_group_cache_size must be greater than 0 when set")
	}
	if args.Config.EBPF.KafkaConsumerGroupTTL < 0 {
		return fmt.Errorf("ebpf.kafka_consumer_group_ttl must be greater than 0 when set")
	}
	if v := args.Config.EBPF.GoHTTPClientBufferTimeout; v != nil && *v < 0 {
		return fmt.Errorf("ebpf.go_http_client_buffer_timeout must be greater than or equal to 0")
	}

	// If traces block is defined with instrumentations, output section must be defined
	if complete && (len(args.Config.Traces.Instrumentations) > 0 || args.Config.Traces.Sampler.Name != "") {
		if args.Output == nil {
			return fmt.Errorf("traces block is defined but output section is missing. When using traces configuration, you must define an output block")
		}
	}

	if complete && hasAppFeature {
		// Check if any discovery method is configured (new or legacy)
		hasAnyDiscovery := len(args.Config.Discovery.Services) > 0 ||
			len(args.Config.Discovery.Survey) > 0 ||
			len(args.Config.Discovery.Instrument) > 0 ||
			args.Config.Discovery.InstrumentAllLocal

		if !hasAnyDiscovery {
			return fmt.Errorf("discovery.services, discovery.instrument, discovery.survey, or discovery.instrument_all_local is required when application features are enabled")
		}
	}

	// Validate selectors even when only traces or network metrics are enabled.
	for _, section := range []struct {
		name     string
		services Services
	}{
		{"discovery", args.Config.Discovery.Services},
		{"instrument", args.Config.Discovery.Instrument},
		{"exclude_services", args.Config.Discovery.ExcludeServices},
		{"exclude_instrument", args.Config.Discovery.ExcludeInstrument},
		{"default_exclude_services", args.Config.Discovery.DefaultExcludeServices},
		{"default_exclude_instrument", args.Config.Discovery.DefaultExcludeInstrument},
	} {
		if err := section.services.Validate(); err != nil {
			return fmt.Errorf("invalid %s configuration: %w", section.name, err)
		}
	}

	// Validate per-service samplers for legacy services
	for i, service := range args.Config.Discovery.Services {
		if err := service.Sampler.Validate(); err != nil {
			return fmt.Errorf("invalid sampler configuration in discovery.services[%d]: %s", i, err.Error())
		}
	}

	// Validate per-service samplers for new instrument field
	for i, service := range args.Config.Discovery.Instrument {
		if err := service.Sampler.Validate(); err != nil {
			return fmt.Errorf("invalid sampler configuration in discovery.instrument[%d]: %s", i, err.Error())
		}
	}

	// Validate per-service samplers for survey field
	for i, service := range args.Config.Discovery.Survey {
		if err := service.Service.Sampler.Validate(); err != nil {
			return fmt.Errorf("invalid sampler configuration in discovery.survey[%d]: %s", i, err.Error())
		}
	}

	if complete && args.Config.InternalMetrics.Exporter == "otel" && (args.Output == nil || len(args.Output.Metrics) == 0) {
		return fmt.Errorf("internal_metrics.exporter = \"otel\" requires output.metrics to be configured")
	}

	return nil
}

// Validate validates the Traces configuration
func (args Traces) Validate() error {
	for _, instrumentation := range args.Instrumentations {
		if !validInstrumentation(instrumentation) {
			return fmt.Errorf("traces.instrumentations: invalid value %q", instrumentation)
		}
	}

	// Validate the global sampler config
	if err := args.Sampler.Validate(); err != nil {
		return fmt.Errorf("invalid global sampler configuration: %s", err.Error())
	}

	return nil
}

func (args ServiceMetrics) Validate() error {
	return (Metrics{Features: args.Features}).Validate()
}

func (args OpenAICompatibleGateway) Validate() error {
	if args.Host == "" {
		return fmt.Errorf("openai_compatible.gateways.host must not be empty")
	}
	if args.Port < 0 || args.Port > 65535 {
		return fmt.Errorf("openai_compatible.gateways.port must be between 0 and 65535")
	}
	return nil
}

func (args AvoidedServices) Validate() error {
	if args.Limit != nil && *args.Limit < 0 {
		return fmt.Errorf("internal_metrics.avoided_services.limit must be greater than or equal to 0")
	}
	return nil
}

func (args HTTPParsingRule) Validate() error {
	if args.ObfuscationString != nil && args.Action != "obfuscate" {
		return fmt.Errorf("enrichment.rules.obfuscation_string requires action = \"obfuscate\"")
	}
	return nil
}
