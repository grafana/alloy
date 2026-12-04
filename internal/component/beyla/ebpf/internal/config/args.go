package config

import (
	"time"

	"github.com/grafana/alloy/internal/component/otelcol"
)

// Config is the configuration of Beyla that can be split across beyla.config
// components and merged by beyla.ebpf. It has everything of Arguments except the
// attributes that only make sense on beyla.ebpf and the deprecated top-level ones.
type Config struct {
	Exceptions           *Exceptions          `alloy:"exceptions,block,optional"`
	LogLevel             string               `alloy:"log_level,attr,optional"`
	TracePrinter         string               `alloy:"trace_printer,attr,optional"`
	EnforceSysCaps       bool                 `alloy:"enforce_sys_caps,attr,optional"`
	Routes               Routes               `alloy:"routes,block,optional"`
	Attributes           Attributes           `alloy:"attributes,block,optional"`
	Discovery            Discovery            `alloy:"discovery,block,optional"`
	Metrics              Metrics              `alloy:"metrics,block,optional"`
	Traces               Traces               `alloy:"traces,block,optional"`
	EBPF                 EBPF                 `alloy:"ebpf,block,optional"`
	Filters              Filters              `alloy:"filters,block,optional"`
	Injector             Injector             `alloy:"injector,block,optional"`
	Stats                Stats                `alloy:"stats,block,optional"`
	InternalMetrics      InternalMetrics      `alloy:"internal_metrics,block,optional"`
	Javaagent            Javaagent            `alloy:"javaagent,block,optional"`
	Nodejs               Nodejs               `alloy:"nodejs,block,optional"`
	Rust                 Rust                 `alloy:"rust,block,optional"`
	JVMRuntimeMetrics    JVMRuntimeMetrics    `alloy:"jvm_runtime_metrics,block,optional"`
	DotnetRuntimeMetrics DotnetRuntimeMetrics `alloy:"dotnet_runtime_metrics,block,optional"`
	CloudMetadata        CloudMetadata        `alloy:"cloud_metadata,block,optional"`
	NameResolver         NameResolver         `alloy:"name_resolver,block,optional"`
	PeerMetadata         PeerMetadata         `alloy:"peer_metadata,block,optional"`
}

// Arguments configures the Beyla component.
type Arguments struct {
	Config Config `alloy:",squash"`

	Output *otelcol.ConsumerArguments `alloy:"output,block,optional"`

	// Configs holds configs from beyla.config components, merged in order and
	// then with the configuration set inline. Experimental.
	Configs []Fragment `alloy:"configs,attr,optional"`

	// Deprecated: Use discovery.services instead.
	Port string `alloy:"open_port,attr,optional"`
	// Deprecated: Use discovery.services instead.
	ExecutableName string `alloy:"executable_name,attr,optional"`
	// Deprecated: Use log_level = "debug" instead.
	Debug bool `alloy:"debug,attr,optional"`
}

type Attributes struct {
	ExtraGroupAttributes          map[string][]string  `alloy:"extra_group_attributes,attr,optional"`
	SensitiveQueryParams          SensitiveQueryParams `alloy:"sensitive_query_params,block,optional"`
	Kubernetes                    KubernetesDecorator  `alloy:"kubernetes,block"`
	InstanceID                    InstanceIDConfig     `alloy:"instance_id,block,optional"`
	Select                        Selections           `alloy:"select,block,optional"`
	HostID                        HostIDConfig         `alloy:"host_id,block,optional"`
	MetadataRetry                 RetryConfig          `alloy:"metadata_retry,block,optional"`
	MetricSpanNamesLimit          int                  `alloy:"metric_span_names_limit,attr,optional"`
	RenameUnresolvedHosts         string               `alloy:"rename_unresolved_hosts,attr,optional"`
	RenameUnresolvedHostsIncoming string               `alloy:"rename_unresolved_hosts_incoming,attr,optional"`
	RenameUnresolvedHostsOutgoing string               `alloy:"rename_unresolved_hosts_outgoing,attr,optional"`
	SanitizeSQLQueryText          bool                 `alloy:"sanitize_sql_query_text,attr,optional"`
}

type HostIDConfig struct {
	Override string `alloy:"override,attr,optional"`
}

type RetryConfig struct {
	Timeout       time.Duration `alloy:"timeout,attr,optional"`
	StartInterval time.Duration `alloy:"start_interval,attr,optional"`
	MaxInterval   time.Duration `alloy:"max_interval,attr,optional"`
}

type KubernetesDecorator struct {
	MetaSourceLabels         MetaSourceLabels    `alloy:"meta_source_labels,block,optional"`
	Enable                   string              `alloy:"enable,attr"`
	ClusterName              string              `alloy:"cluster_name,attr,optional"`
	InformersSyncTimeout     time.Duration       `alloy:"informers_sync_timeout,attr,optional"`
	InformersResyncPeriod    time.Duration       `alloy:"informers_resync_period,attr,optional"`
	DisableInformers         []string            `alloy:"disable_informers,attr,optional"`
	MetaRestrictLocalNode    bool                `alloy:"meta_restrict_local_node,attr,optional"`
	MetaCacheAddress         string              `alloy:"meta_cache_address,attr,optional"`
	ReconnectInitialInterval time.Duration       `alloy:"reconnect_initial_interval,attr,optional"`
	DropExternal             bool                `alloy:"drop_external,attr,optional"`
	KubeconfigPath           string              `alloy:"kubeconfig_path,attr,optional"`
	ResourceLabels           map[string][]string `alloy:"resource_labels,attr,optional"`
	ServiceNameTemplate      string              `alloy:"service_name_template,attr,optional"`
}

type InstanceIDConfig struct {
	// Pointer so an explicit dns=false survives to Beyla (its default is true).
	HostnameDNSResolution *bool  `alloy:"dns,attr,optional"`
	OverrideHostname      string `alloy:"override_hostname,attr,optional"`
}

type Selection struct {
	Section string   `alloy:"attr,attr"`
	Include []string `alloy:"include,attr,optional"`
	Exclude []string `alloy:"exclude,attr,optional"`
}

type Selections []Selection

type Services []Service

type Service struct {
	ContainerName string         `alloy:"container_name,attr,optional"`
	TargetPIDs    []uint32       `alloy:"target_pids,attr,optional"`
	Metrics       ServiceMetrics `alloy:"metrics,block,optional"`
	Routes        ServiceRoutes  `alloy:"routes,block,optional"`
	// Pointers distinguish an omitted predicate from an invalid empty pattern.
	ServiceName      *string           `alloy:"service_name,attr,optional"`
	ServiceNamespace *string           `alloy:"service_namespace,attr,optional"`
	Name             string            `alloy:"name,attr,optional"`
	Namespace        string            `alloy:"namespace,attr,optional"`
	OpenPorts        string            `alloy:"open_ports,attr,optional"`
	Path             string            `alloy:"exe_path,attr,optional"`
	CmdArgs          string            `alloy:"cmd_args,attr,optional"`
	Kubernetes       KubernetesService `alloy:"kubernetes,block,optional"`
	ContainersOnly   bool              `alloy:"containers_only,attr,optional"`
	ExportModes      []string          `alloy:"exports,attr,optional"`
	Sampler          SamplerConfig     `alloy:"sampler,block,optional"`
	Languages        string            `alloy:"languages,attr,optional"`
}

type KubernetesService struct {
	ContainerName   string            `alloy:"container_name,attr,optional"`
	CronJobName     string            `alloy:"cronjob_name,attr,optional"`
	JobName         string            `alloy:"job_name,attr,optional"`
	Namespace       string            `alloy:"namespace,attr,optional"`
	PodName         string            `alloy:"pod_name,attr,optional"`
	DeploymentName  string            `alloy:"deployment_name,attr,optional"`
	ReplicaSetName  string            `alloy:"replicaset_name,attr,optional"`
	StatefulSetName string            `alloy:"statefulset_name,attr,optional"`
	DaemonSetName   string            `alloy:"daemonset_name,attr,optional"`
	OwnerName       string            `alloy:"owner_name,attr,optional"`
	PodLabels       map[string]string `alloy:"pod_labels,attr,optional"`
	PodAnnotations  map[string]string `alloy:"pod_annotations,attr,optional"`
}

type Metrics struct {
	DisableBuildInfo                bool                  `alloy:"disable_build_info,attr,optional"`
	ServiceCacheSize                int                   `alloy:"service_cache_size,attr,optional"`
	Features                        []string              `alloy:"features,attr,optional"`
	Instrumentations                []string              `alloy:"instrumentations,attr,optional"`
	AllowServiceGraphSelfReferences bool                  `alloy:"allow_service_graph_self_references,attr,optional"`
	Network                         Network               `alloy:"network,block,optional"`
	ExtraResourceLabels             []string              `alloy:"extra_resource_labels,attr,optional"`
	ExtraSpanResourceLabels         []string              `alloy:"extra_span_resource_labels,attr,optional"`
	ExemplarFilter                  string                `alloy:"exemplar_filter,attr,optional"`
	TTL                             time.Duration         `alloy:"ttl,attr,optional"`
	Buckets                         Buckets               `alloy:"buckets,block,optional"`
	NativeHistogram                 NativeHistogramConfig `alloy:"native_histogram,block,optional"`
}

type Buckets struct {
	DurationHistogram                     []float64 `alloy:"duration_histogram,attr,optional"`
	RequestSizeHistogram                  []float64 `alloy:"request_size_histogram,attr,optional"`
	ResponseSizeHistogram                 []float64 `alloy:"response_size_histogram,attr,optional"`
	StatTCPRTTHistogram                   []float64 `alloy:"stat_tcp_rtt_histogram,attr,optional"`
	GenAIClientOperationDurationHistogram []float64 `alloy:"gen_ai_client_operation_duration_histogram,attr,optional"`
	GenAIClientTokenUsageHistogram        []float64 `alloy:"gen_ai_client_token_usage_histogram,attr,optional"`
	JVMGCDurationHistogram                []float64 `alloy:"jvm_gc_duration_histogram,attr,optional"`
	V8JSGCDurationHistogram               []float64 `alloy:"v8js_gc_duration_histogram,attr,optional"`
}

type NativeHistogramConfig struct {
	BucketFactor     float64       `alloy:"bucket_factor,attr,optional"`
	MaxBucketNumber  int           `alloy:"max_bucket_number,attr,optional"`
	MinResetDuration time.Duration `alloy:"min_reset_duration,attr,optional"`
}

type Traces struct {
	Instrumentations []string      `alloy:"instrumentations,attr,optional"`
	Sampler          SamplerConfig `alloy:"sampler,block,optional"`
}

type Network struct {
	// Deprecated: Add "network" to metrics.features instead
	Enable             bool          `alloy:"enable,attr,optional"`
	Source             string        `alloy:"source,attr,optional"`
	AgentIP            string        `alloy:"agent_ip,attr,optional"`
	AgentIPIface       string        `alloy:"agent_ip_iface,attr,optional"`
	AgentIPType        string        `alloy:"agent_ip_type,attr,optional"`
	Interfaces         []string      `alloy:"interfaces,attr,optional"`
	ExcludeInterfaces  []string      `alloy:"exclude_interfaces,attr,optional"`
	Protocols          []string      `alloy:"protocols,attr,optional"`
	ExcludeProtocols   []string      `alloy:"exclude_protocols,attr,optional"`
	CacheMaxFlows      int           `alloy:"cache_max_flows,attr,optional"`
	CacheActiveTimeout time.Duration `alloy:"cache_active_timeout,attr,optional"`
	Direction          string        `alloy:"direction,attr,optional"`
	Sampling           int           `alloy:"sampling,attr,optional"`
	CIDRs              []string      `alloy:"cidrs,attr,optional"`
	Deduper            string        `alloy:"deduper,attr,optional"`
	DeduperFCTTL       time.Duration `alloy:"deduper_fc_ttl,attr,optional"`
	GuessPorts         string        `alloy:"guess_ports,attr,optional"`
	ListenInterfaces   string        `alloy:"listen_interfaces,attr,optional"`
	ListenPollPeriod   time.Duration `alloy:"listen_poll_period,attr,optional"`
	PrintFlows         bool          `alloy:"print_flows,attr,optional"`
	GeoIp              GeoIP         `alloy:"geo_ip,block,optional"`
	ReverseDns         ReverseDNS    `alloy:"reverse_dns,block,optional"`
}

type InternalMetrics struct {
	AvoidedServices         AvoidedServices `alloy:"avoided_services,block,optional"`
	BpfMetricScrapeInterval time.Duration   `alloy:"bpf_metric_scrape_interval,attr,optional"`
	Exporter                string          `alloy:"exporter,attr,optional"`
}

type OpenAIPayloadExtraction struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type AnthropicPayloadExtraction struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type Filters struct {
	Stats       AttributeFamilies `alloy:"stats,block,optional"`
	Application AttributeFamilies `alloy:"application,block,optional"`
	Network     AttributeFamilies `alloy:"network,block,optional"`
}

type AttributeFamilies []AttributeFamily

type AttributeFamily struct {
	Attr          string `alloy:"attr,attr"`
	Match         string `alloy:"match,attr,optional"`
	NotMatch      string `alloy:"not_match,attr,optional"`
	GreaterThan   *int   `alloy:"greater_than,attr,optional"`
	GreaterEquals *int   `alloy:"greater_equals,attr,optional"`
	Equals        *int   `alloy:"equals,attr,optional"`
	NotEquals     *int   `alloy:"not_equals,attr,optional"`
	LessEquals    *int   `alloy:"less_equals,attr,optional"`
	LessThan      *int   `alloy:"less_than,attr,optional"`
}
