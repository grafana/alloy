package config

import (
	"time"

	"github.com/grafana/alloy/syntax/alloytypes"
)

type RouteHarvestingConfig struct {
	JavaHarvestDelay time.Duration `alloy:"java_harvest_delay,attr,optional"`
}

type Discovery struct {
	BpfPidFilterOff                            bool          `alloy:"bpf_pid_filter_off,attr,optional"`
	DefaultExcludeInstrument                   Services      `alloy:"default_exclude_instrument,block,optional"`
	DefaultExcludeServices                     Services      `alloy:"default_exclude_services,block,optional"`
	DefaultOtlpGrpcPort                        int           `alloy:"default_otlp_grpc_port,attr,optional"`
	DisabledRouteHarvesters                    []string      `alloy:"disabled_route_harvesters,attr,optional"`
	ExcludeInstrument                          Services      `alloy:"exclude_instrument,block,optional"`
	ExcludeOTelInstrumentedServices            *bool         `alloy:"exclude_otel_instrumented_services,attr,optional"`
	ExcludeOtelInstrumentedServicesSpanMetrics bool          `alloy:"exclude_otel_instrumented_services_span_metrics,attr,optional"`
	ExcludeServices                            Services      `alloy:"exclude_services,block,optional"`
	ExcludedLinuxSystemPaths                   []string      `alloy:"excluded_linux_system_paths,attr,optional"`
	Instrument                                 Services      `alloy:"instrument,block,optional"`
	InstrumentAllLocal                         bool          `alloy:"instrument_all_local,attr,optional"`
	MinProcessAge                              time.Duration `alloy:"min_process_age,attr,optional"`
	PollInterval                               time.Duration `alloy:"poll_interval,attr,optional"`
	// Pointer preserves an explicit zero, which disables periodic process context reads.
	ProcessContextPollInterval *time.Duration        `alloy:"process_context_poll_interval,attr,optional"`
	RouteHarvesterAdvanced     RouteHarvestingConfig `alloy:"route_harvester_advanced,block,optional"`
	RouteHarvesterTimeout      time.Duration         `alloy:"route_harvester_timeout,attr,optional"`
	Services                   Services              `alloy:"services,block,optional"`
	SkipGoSpecificTracers      bool                  `alloy:"skip_go_specific_tracers,attr,optional"`
	Survey                     SurveyServices        `alloy:"survey,block,optional"`
}

// SurveyServices are the discovery.survey selectors. They take the same criteria as
// Services, plus socket_apps.
type SurveyServices []SurveyService

type SurveyService struct {
	Service    Service    `alloy:",squash"`
	SocketApps SocketApps `alloy:"socket_apps,block,optional"`
}

// SocketApps holds a survey candidate back until Beyla observes it using sockets.
type SocketApps struct {
	Enabled bool `alloy:"enabled,attr,optional"`
	NonRoot bool `alloy:"non_root,attr,optional"`
}

type EBPFBufferSizes struct {
	Aerospike int `alloy:"aerospike,attr,optional"`
	Http      int `alloy:"http,attr,optional"`
	Kafka     int `alloy:"kafka,attr,optional"`
	Mssql     int `alloy:"mssql,attr,optional"`
	Mysql     int `alloy:"mysql,attr,optional"`
	Postgres  int `alloy:"postgres,attr,optional"`
	Tcp       int `alloy:"tcp,attr,optional"`
}

type EBPFMapsConfig struct {
	GlobalScaleFactor int `alloy:"global_scale_factor,attr,optional"`
}

type AWSConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type ElasticsearchConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type HTTPParsingDefaultAction struct {
	Body    string `alloy:"body,attr,optional"`
	Headers string `alloy:"headers,attr,optional"`
}

type HTTPParsingPolicy struct {
	DefaultAction     HTTPParsingDefaultAction `alloy:"default_action,block,optional"`
	ObfuscationString string                   `alloy:"obfuscation_string,attr,optional"`
}

type HTTPParsingMatch struct {
	ResponseStatusCode   NumericRange `alloy:"response_status_code,block,optional"`
	CaseSensitive        bool         `alloy:"case_sensitive,attr,optional"`
	Methods              []string     `alloy:"methods,attr,optional"`
	ObfuscationJsonPaths []string     `alloy:"obfuscation_json_paths,attr,optional"`
	Patterns             []string     `alloy:"patterns,attr,optional"`
	UrlPathPatterns      []string     `alloy:"url_path_patterns,attr,optional"`
}

type HTTPParsingRule struct {
	ObfuscationString *string          `alloy:"obfuscation_string,attr,optional"`
	Action            string           `alloy:"action,attr,optional"`
	Match             HTTPParsingMatch `alloy:"match,block,optional"`
	Scope             string           `alloy:"scope,attr,optional"`
	Type              string           `alloy:"type,attr,optional"`
}

type EnrichmentConfig struct {
	Enabled bool              `alloy:"enabled,attr,optional"`
	Policy  HTTPParsingPolicy `alloy:"policy,block,optional"`
	Rules   []HTTPParsingRule `alloy:"rules,block,optional"`
}

type GeminiConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type BedrockConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type CohereConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type EmbeddingProviderConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type MCPConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type QwenConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type RerankConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type RetrievalConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type GraphQLConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type JSONRPCConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type SQLPPConfig struct {
	Enabled          bool     `alloy:"enabled,attr,optional"`
	EndpointPatterns []string `alloy:"endpoint_patterns,attr,optional"`
}

type HTTPPayloadExtraction struct {
	Ollama           OllamaConfig               `alloy:"ollama,block,optional"`
	OpenAICompatible OpenAICompatibleConfig     `alloy:"openai_compatible,block,optional"`
	Aws              AWSConfig                  `alloy:"aws,block,optional"`
	Elasticsearch    ElasticsearchConfig        `alloy:"elasticsearch,block,optional"`
	Enrichment       EnrichmentConfig           `alloy:"enrichment,block,optional"`
	OpenAI           OpenAIPayloadExtraction    `alloy:"openai,block,optional"`
	Anthropic        AnthropicPayloadExtraction `alloy:"anthropic,block,optional"`
	Gemini           GeminiConfig               `alloy:"gemini,block,optional"`
	Bedrock          BedrockConfig              `alloy:"bedrock,block,optional"`
	Cohere           CohereConfig               `alloy:"cohere,block,optional"`
	Embedding        EmbeddingProviderConfig    `alloy:"embedding,block,optional"`
	Mcp              MCPConfig                  `alloy:"mcp,block,optional"`
	Qwen             QwenConfig                 `alloy:"qwen,block,optional"`
	Rerank           RerankConfig               `alloy:"rerank,block,optional"`
	Retrieval        RetrievalConfig            `alloy:"retrieval,block,optional"`
	Graphql          GraphQLConfig              `alloy:"graphql,block,optional"`
	Jsonrpc          JSONRPCConfig              `alloy:"jsonrpc,block,optional"`
	Sqlpp            SQLPPConfig                `alloy:"sqlpp,block,optional"`
}

type PayloadExtraction struct {
	HTTP HTTPPayloadExtraction `alloy:"http,block,optional"`
}

type RedisDBCacheConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
	MaxSize int  `alloy:"max_size,attr,optional"`
}

type EBPF struct {
	BatchLength          int             `alloy:"batch_length,attr,optional"`
	BatchTimeout         time.Duration   `alloy:"batch_timeout,attr,optional"`
	BpfDebug             bool            `alloy:"bpf_debug,attr,optional"`
	BpfFsPath            string          `alloy:"bpf_fs_path,attr,optional"`
	BufferSizes          EBPFBufferSizes `alloy:"buffer_sizes,block,optional"`
	ContextPropagation   string          `alloy:"context_propagation,attr,optional"`
	CouchbaseDbCacheSize int             `alloy:"couchbase_db_cache_size,attr,optional"`
	DisableBlackBoxCp    bool            `alloy:"disable_black_box_cp,attr,optional"`
	DnsRequestTimeout    time.Duration   `alloy:"dns_request_timeout,attr,optional"`
	ForceBpfMapReader    string          `alloy:"force_bpf_map_reader,attr,optional"`
	// Pointer preserves an explicit zero, which disables Go HTTP client event deferral.
	GoHTTPClientBufferTimeout           *time.Duration     `alloy:"go_http_client_buffer_timeout,attr,optional"`
	HeuristicSQLDetect                  bool               `alloy:"heuristic_sql_detect,attr,optional"`
	HighRequestVolume                   bool               `alloy:"high_request_volume,attr,optional"`
	HTTPRequestTimeout                  time.Duration      `alloy:"http_request_timeout,attr,optional"`
	InstrumentCuda                      int                `alloy:"instrument_cuda,attr,optional"`
	KafkaConsumerGroupCacheSize         int                `alloy:"kafka_consumer_group_cache_size,attr,optional"`
	KafkaConsumerGroupTTL               time.Duration      `alloy:"kafka_consumer_group_ttl,attr,optional"`
	KafkaTopicUuidCacheSize             int                `alloy:"kafka_topic_uuid_cache_size,attr,optional"`
	MapsConfig                          EBPFMapsConfig     `alloy:"maps_config,block,optional"`
	MaxTransactionTime                  time.Duration      `alloy:"max_transaction_time,attr,optional"`
	MongoRequestsCacheSize              int                `alloy:"mongo_requests_cache_size,attr,optional"`
	MssqlPreparedStatementsCacheSize    int                `alloy:"mssql_prepared_statements_cache_size,attr,optional"`
	MysqlPreparedStatementsCacheSize    int                `alloy:"mysql_prepared_statements_cache_size,attr,optional"`
	OverrideBpfloopEnabled              bool               `alloy:"override_bpfloop_enabled,attr,optional"`
	PayloadExtraction                   PayloadExtraction  `alloy:"payload_extraction,block,optional"`
	PopulateTraceContext                bool               `alloy:"populate_trace_context,attr,optional"`
	PostgresPreparedStatementsCacheSize int                `alloy:"postgres_prepared_statements_cache_size,attr,optional"`
	ProtocolDebug                       bool               `alloy:"protocol_debug_print,attr,optional"`
	RedisDbCache                        RedisDBCacheConfig `alloy:"redis_db_cache,block,optional"`
	StatsWakeupDataBytes                int                `alloy:"stats_wakeup_data_bytes,attr,optional"`
	TrackRequestHeaders                 bool               `alloy:"track_request_headers,attr,optional"`
	TrafficControlBackend               string             `alloy:"traffic_control_backend,attr,optional"`
	WakeupLen                           int                `alloy:"wakeup_len,attr,optional"`
}

type SDKExportedSignals struct {
	Logs    *bool `alloy:"logs,attr,optional"`
	Metrics *bool `alloy:"metrics,attr,optional"`
	Traces  *bool `alloy:"traces,attr,optional"`
}

type SDKResource struct {
	AddK8sIpAttribute                 bool              `alloy:"add_k8s_ip_attribute,attr,optional"`
	AddK8sUidAttributes               bool              `alloy:"add_k8s_uid_attributes,attr,optional"`
	Attributes                        map[string]string `alloy:"attributes,attr,optional"`
	UseK8sLabelsForResourceAttributes bool              `alloy:"use_k8s_labels_for_resource_attributes,attr,optional"`
}

type SamplerConfig struct {
	Arg  string `alloy:"arg,attr,optional"`
	Name string `alloy:"name,attr,optional"`
}

type WebhookConfig struct {
	ExternalDeploymentName string `alloy:"external_deployment_name,attr,optional"`
}

type Injector struct {
	EnabledSdks          []string           `alloy:"enabled_sdks,attr,optional"`
	ExcludeInstrument    Services           `alloy:"exclude_instrument,block,optional"`
	ExporterOtlpEndpoint string             `alloy:"exporter_otlp_endpoint,attr,optional"`
	ExporterOtlpProtocol string             `alloy:"exporter_otlp_protocol,attr,optional"`
	ImageVersion         string             `alloy:"image_version,attr,optional"`
	Instrument           Services           `alloy:"instrument,block,optional"`
	OtelExportedSignals  SDKExportedSignals `alloy:"otel_exported_signals,block,optional"`
	Resources            SDKResource        `alloy:"resources,block,optional"`
	TracePropagators     []string           `alloy:"trace_propagators,attr,optional"`
	TraceSampler         SamplerConfig      `alloy:"trace_sampler,block,optional"`
	Webhook              WebhookConfig      `alloy:"webhook,block,optional"`
	DisableAutoRestart   bool               `alloy:"disable_auto_restart,attr,optional"`
}

type Javaagent struct {
	AttachTimeout        time.Duration `alloy:"attach_timeout,attr,optional"`
	Debug                bool          `alloy:"debug,attr,optional"`
	DebugInstrumentation bool          `alloy:"debug_instrumentation,attr,optional"`
	Enabled              *bool         `alloy:"enabled,attr,optional"`
}

type JVMRuntimeMetrics struct {
	// Deprecated: Add "application_runtime" to metrics.features instead. Beyla
	// no longer has an enabled switch for JVM runtime metrics; this field is
	// kept only so existing configs don't fail to parse, but has no effect.
	Enabled          bool          `alloy:"enabled,attr,optional"`
	SamplingInterval time.Duration `alloy:"sampling_interval,attr,optional"`
}

type DotnetRuntimeMetrics struct {
	SamplingInterval time.Duration `alloy:"sampling_interval,attr,optional"`
	Timeout          time.Duration `alloy:"timeout,attr,optional"`
}

type CloudMetadata struct {
	ClusterName     string          `alloy:"cluster_name,attr,optional"`
	Region          string          `alloy:"region,attr,optional"`
	RefreshInterval time.Duration   `alloy:"refresh_interval,attr,optional"`
	Route53         Route53Metadata `alloy:"route53,block,optional"`
}

type Route53Metadata struct {
	HostedZoneIDs   []string      `alloy:"hosted_zone_ids,attr,optional"`
	RefreshInterval time.Duration `alloy:"refresh_interval,attr,optional"`
}

type NameResolver struct {
	Sources     []string      `alloy:"sources,attr,optional"`
	CacheLen    int           `alloy:"cache_len,attr,optional"`
	CacheExpiry time.Duration `alloy:"cache_expiry,attr,optional"`
	// Deprecated: Use cloud_metadata.refresh_interval instead. Beyla v3.41.0 moved the
	// ECS inventory refresh interval there, where it also applies to the gce and azure sources.
	ECS   ECSNameResolver   `alloy:"ecs,block,optional"`
	GCE   GCENameResolver   `alloy:"gce,block,optional"`
	Azure AzureNameResolver `alloy:"azure,block,optional"`
}

type ECSNameResolver struct {
	// Deprecated: Use cloud_metadata.refresh_interval instead.
	RefreshInterval time.Duration `alloy:"refresh_interval,attr,optional"`
}

// GCENameResolver scopes the gce source. Empty values use the detected GCE metadata.
type GCENameResolver struct {
	Endpoint  string `alloy:"endpoint,attr,optional"`
	ProjectID string `alloy:"project_id,attr,optional"`
	Zone      string `alloy:"zone,attr,optional"`
}

// PeerMetadata configures how Beyla exchanges service metadata with peers or a central service.
type PeerMetadata struct {
	Enabled          bool              `alloy:"enabled,attr,optional"`
	Mode             string            `alloy:"mode,attr,optional"`
	ListenAddress    string            `alloy:"listen_address,attr,optional"`
	Port             int               `alloy:"port,attr,optional"`
	PeerCIDRs        []string          `alloy:"peer_cidrs,attr,optional"`
	RefreshInterval  time.Duration     `alloy:"refresh_interval,attr,optional"`
	CallerTTL        time.Duration     `alloy:"caller_ttl,attr,optional"`
	CacheTTL         time.Duration     `alloy:"cache_ttl,attr,optional"`
	RequestTimeout   time.Duration     `alloy:"request_timeout,attr,optional"`
	MaxPeers         int               `alloy:"max_peers,attr,optional"`
	MaxConcurrent    int               `alloy:"max_concurrent,attr,optional"`
	MaxCallerEntries int               `alloy:"max_caller_entries,attr,optional"`
	MaxResponseBytes int               `alloy:"max_response_bytes,attr,optional"`
	MaxCacheBytes    int               `alloy:"max_cache_bytes,attr,optional"`
	Token            alloytypes.Secret `alloy:"token,attr,optional"`

	TLS     PeerMetadataTLS     `alloy:"tls,block,optional"`
	Central PeerMetadataCentral `alloy:"central,block,optional"`
}

type PeerMetadataCentral struct {
	Address string `alloy:"address,attr,optional"`
}

type PeerMetadataTLS struct {
	Enabled    bool   `alloy:"enabled,attr,optional"`
	CertFile   string `alloy:"cert_file,attr,optional"`
	KeyFile    string `alloy:"key_file,attr,optional"`
	CAFile     string `alloy:"ca_file,attr,optional"`
	ServerName string `alloy:"server_name,attr,optional"`
}

// AzureNameResolver scopes the azure source. Empty values use the detected Azure metadata.
type AzureNameResolver struct {
	ResourceGroup  string `alloy:"resource_group,attr,optional"`
	SubscriptionID string `alloy:"subscription_id,attr,optional"`
}

type Nodejs struct {
	Enabled     *bool `alloy:"enabled,attr,optional"`
	ManualSpans bool  `alloy:"manual_spans,attr,optional"`
}

type Rust struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type SensitiveQueryParams struct {
	Add    []string `alloy:"add,attr,optional"`
	Remove []string `alloy:"remove,attr,optional"`
}

type MetaSourceLabels struct {
	ServiceName      string `alloy:"service_name,attr,optional"`
	ServiceNamespace string `alloy:"service_namespace,attr,optional"`
}

type ServiceMetrics struct {
	Features []string `alloy:"features,attr,optional"`
}

type ServiceRoutes struct {
	Incoming []string `alloy:"incoming,attr,optional"`
	Outgoing []string `alloy:"outgoing,attr,optional"`
}

type NumericRange struct {
	GreaterThan   *int `alloy:"greater_than,attr,optional"`
	GreaterEquals *int `alloy:"greater_equals,attr,optional"`
	Equals        *int `alloy:"equals,attr,optional"`
	NotEquals     *int `alloy:"not_equals,attr,optional"`
	LessEquals    *int `alloy:"less_equals,attr,optional"`
	LessThan      *int `alloy:"less_than,attr,optional"`
}

type OllamaConfig struct {
	Enabled bool `alloy:"enabled,attr,optional"`
}

type OpenAICompatibleConfig struct {
	Enabled  bool                      `alloy:"enabled,attr,optional"`
	Gateways []OpenAICompatibleGateway `alloy:"gateways,block,optional"`
}

type OpenAICompatibleGateway struct {
	Host     string `alloy:"host,attr"`
	Port     int    `alloy:"port,attr,optional"`
	Provider string `alloy:"provider,attr,optional"`
}

type AvoidedServices struct {
	Disabled bool `alloy:"disabled,attr,optional"`
	// Pointer preserves zero, which selects the OpenTelemetry default cardinality limit.
	Limit *int `alloy:"limit,attr,optional"`
}

type Routes struct {
	IgnoredEvents             string   `alloy:"ignore_mode,attr,optional"`
	IgnorePatterns            []string `alloy:"ignored_patterns,attr,optional"`
	MaxPathSegmentCardinality int      `alloy:"max_path_segment_cardinality,attr,optional"`
	Patterns                  []string `alloy:"patterns,attr,optional"`
	Unmatch                   string   `alloy:"unmatched,attr,optional"`
	WildcardChar              string   `alloy:"wildcard_char,attr,optional"`
}

type IPInfoConfig struct {
	Path string `alloy:"path,attr,optional"`
}

type MaxMindConfig struct {
	AsnPath     string `alloy:"asn_path,attr,optional"`
	CountryPath string `alloy:"country_path,attr,optional"`
}

type GeoIP struct {
	CacheExpiry time.Duration `alloy:"cache_expiry,attr,optional"`
	CacheLen    int           `alloy:"cache_len,attr,optional"`
	Ipinfo      IPInfoConfig  `alloy:"ipinfo,block,optional"`
	Maxmind     MaxMindConfig `alloy:"maxmind,block,optional"`
}

type ReverseDNS struct {
	CacheExpiry time.Duration `alloy:"cache_expiry,attr,optional"`
	CacheLen    int           `alloy:"cache_len,attr,optional"`
	Type        string        `alloy:"type,attr,optional"`
}

type Stats struct {
	AgentIP      string     `alloy:"agent_ip,attr,optional"`
	AgentIPIface string     `alloy:"agent_ip_iface,attr,optional"`
	AgentIPType  string     `alloy:"agent_ip_type,attr,optional"`
	CIDRs        []string   `alloy:"cidrs,attr,optional"`
	GeoIp        GeoIP      `alloy:"geo_ip,block,optional"`
	Print        bool       `alloy:"print_stats,attr,optional"`
	ReverseDns   ReverseDNS `alloy:"reverse_dns,block,optional"`
}
