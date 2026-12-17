module github.com/grafana/alloy/components/receiver/dbo11ypostgres

go 1.27.5

require (
	github.com/grafana/alloy/internal/lib/database_observability v0.0.0-00010101000000-000000000000
	go.opentelemetry.io/collector/component v1.72.0
	go.opentelemetry.io/collector/consumer v1.72.0
	go.opentelemetry.io/collector/receiver v1.72.0
	go.uber.org/zap v1.28.0
)

require (
	github.com/DataDog/go-sqllexer v0.2.7 // indirect
	github.com/aws/aws-sdk-go-v2 v1.51.0 // indirect
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/hashicorp/go-version v1.9.0 // indirect
	github.com/json-iterator/go v1.1.12 // indirect
	github.com/modern-go/concurrent v0.0.0-20180306012644-bacd9c7ef1dd // indirect
	github.com/modern-go/reflect2 v1.0.3-0.20250322232337-35a7c28c31ee // indirect
	github.com/munnerz/goautoneg v0.0.0-20191010083416-a7dc8b61c822 // indirect
	github.com/prometheus/client_golang v1.25.0 // indirect
	github.com/prometheus/client_model v0.6.3 // indirect
	github.com/prometheus/common v0.72.0 // indirect
	github.com/prometheus/procfs v0.22.0 // indirect
	go.opentelemetry.io/collector/featuregate v1.72.0 // indirect
	go.opentelemetry.io/collector/internal/componentalias v0.166.0 // indirect
	go.opentelemetry.io/collector/pdata v1.72.0 // indirect
	go.opentelemetry.io/collector/pipeline v1.72.0 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/grafana/alloy/internal/lib/database_observability => ../../../internal/lib/database_observability
