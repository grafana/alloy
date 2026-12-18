package kafka

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/static/integrations/kafka_exporter"
	"github.com/grafana/alloy/syntax"
)

func TestAlloyUnmarshal(t *testing.T) {
	alloyConfig := `
		instance = "example"
		kafka_uris = ["localhost:9092","localhost:19092"]
		use_sasl_handshake = false
		kafka_version = "2.0.0"
		metadata_refresh_interval = "1m"
		allow_concurrency = true
		max_offsets = 1000
		topics_filter_regex = ".*"
		groups_filter_regex = ".*"
	`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyConfig), &args)

	require.NoError(t, err)
	expected := Arguments{
		Instance:                "example",
		KafkaURIs:               []string{"localhost:9092", "localhost:19092"},
		UseSASLHandshake:        false,
		KafkaVersion:            "2.0.0",
		MetadataRefreshInterval: "1m",
		AllowConcurrent:         true,
		MaxOffsets:              1000,
		PruneIntervalSeconds:    30,
		OffsetShowAll:           true,
		TopicWorkers:            100,
		TopicsFilter:            ".*",
		GroupFilter:             ".*",
		TopicsExclude:           "^$",
		GroupExclude:            "^$",
	}
	require.Equal(t, expected, args)
}

func TestUnmarshalInvalid(t *testing.T) {
	validAlloyConfig := `
		instance = "example"
		kafka_uris = ["localhost:9092","localhost:19092"]
		use_sasl_handshake = false
		kafka_version = "2.0.0"
		metadata_refresh_interval = "1m"
		allow_concurrency = true
		max_offsets = 1000
		topics_filter_regex = ".*"
		groups_filter_regex = ".*"
`

	var args Arguments
	err := syntax.Unmarshal([]byte(validAlloyConfig), &args)
	require.NoError(t, err)

	invalidAlloyConfig := `
		instance = "example"
		kafka_uris = "localhost:9092"
	`
	var invalidArgs Arguments
	err = syntax.Unmarshal([]byte(invalidAlloyConfig), &invalidArgs)
	require.Error(t, err)
}

func TestAlloyConvert(t *testing.T) {
	// Every argument is set to a distinct non-zero value, so a field that is
	// dropped or crossed in Convert shows up.
	orig := Arguments{
		Instance:                "example",
		KafkaURIs:               []string{"localhost:9092", "localhost:19092"},
		UseSASL:                 true,
		UseSASLHandshake:        true,
		SASLUsername:            "user",
		SASLPassword:            "pass",
		SASLMechanism:           "scram-sha512",
		SASLDisablePAFXFast:     true,
		UseTLS:                  true,
		TlsServerName:           "server",
		CAFile:                  "/ca",
		CertFile:                "/cert",
		KeyFile:                 "/key",
		InsecureSkipVerify:      true,
		KafkaVersion:            "2.0.0",
		UseZooKeeperLag:         true,
		ZookeeperURIs:           []string{"zk:2181"},
		ClusterName:             "cluster=a",
		MetadataRefreshInterval: "2m",
		ServiceName:             "svc",
		KerberosConfigPath:      "/krb5.conf",
		Realm:                   "REALM",
		KeyTabPath:              "/keytab",
		KerberosAuthType:        "keytabAuth",
		OffsetShowAll:           true,
		TopicWorkers:            7,
		AllowConcurrent:         true,
		AllowAutoTopicCreation:  true,
		MaxOffsets:              11,
		PruneIntervalSeconds:    13,
		TopicsFilter:            "t.*",
		TopicsExclude:           "t_x",
		GroupFilter:             "g.*",
		GroupExclude:            "g_x",
	}
	converted := orig.Convert()
	expected := kafka_exporter.Config{
		Instance:                "example",
		KafkaURIs:               []string{"localhost:9092", "localhost:19092"},
		UseSASL:                 true,
		UseSASLHandshake:        true,
		SASLUsername:            "user",
		SASLPassword:            "pass",
		SASLMechanism:           "scram-sha512",
		SASLDisablePAFXFast:     true,
		UseTLS:                  true,
		TlsServerName:           "server",
		CAFile:                  "/ca",
		CertFile:                "/cert",
		KeyFile:                 "/key",
		InsecureSkipVerify:      true,
		KafkaVersion:            "2.0.0",
		UseZooKeeperLag:         true,
		ZookeeperURIs:           []string{"zk:2181"},
		ClusterName:             "cluster=a",
		MetadataRefreshInterval: "2m",
		ServiceName:             "svc",
		KerberosConfigPath:      "/krb5.conf",
		Realm:                   "REALM",
		KeyTabPath:              "/keytab",
		KerberosAuthType:        "keytabAuth",
		OffsetShowAll:           true,
		TopicWorkers:            7,
		AllowConcurrent:         true,
		AllowAutoTopicCreation:  true,
		MaxOffsets:              11,
		PruneIntervalSeconds:    13,
		TopicsFilter:            "t.*",
		TopicsExclude:           "t_x",
		GroupFilter:             "g.*",
		GroupExclude:            "g_x",
	}
	require.Equal(t, expected, *converted)

	// The expected config must cover every field, so a new field cannot be
	// left unmapped without this test noticing.
	v := reflect.ValueOf(expected)
	for i := range v.NumField() {
		require.Falsef(t, v.Field(i).IsZero(), "field %s is not set in the test", v.Type().Field(i).Name)
	}
}

// TestDefaultsMatchStaticIntegration keeps the component defaults in step
// with the static integration defaults.
func TestDefaultsMatchStaticIntegration(t *testing.T) {
	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(`kafka_uris = ["localhost:9092"]`), &args))

	expected := kafka_exporter.DefaultConfig
	expected.KafkaURIs = []string{"localhost:9092"}
	require.Equal(t, expected, *args.Convert())
}

func TestCustomizeTarget(t *testing.T) {
	args := Arguments{
		Instance:  "example",
		KafkaURIs: []string{"localhost:9200", "localhost:19200"},
	}

	baseTarget := discovery.Target{}
	newTargets := customizeTarget(baseTarget, args)
	require.Equal(t, 1, len(newTargets))
	val, ok := newTargets[0].Get("instance")
	require.True(t, ok)
	require.Equal(t, "example", val)
}

func TestSASLPassword(t *testing.T) { // #6044
	var exampleAlloyConfig = `
		kafka_uris    = ["broker1"]
		use_sasl      = true 
		sasl_password = "foobar"
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &args)
	require.NoError(t, err)
}
