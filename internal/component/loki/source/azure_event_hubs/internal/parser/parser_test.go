package parser

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/IBM/sarama"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_parseMessage_function_app(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value: readFile(t, "testdata/function_app_logs_message.txt"),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 2)

	expectedLine1 := "{ \"time\": \"2023-03-08T12:06:46Z\",\n\t\"resourceId\": \"AZURE-FUNC-APP\",\n\t\"category\": \"FunctionAppLogs\",\n\t\"operationName\": \"Microsoft.Web/sites/functions/log\",\n\t\"level\": \"Informational\",\n\t\"location\": \"My Location\",\n\t\"properties\": {\n\t\"appName\":\"\",\n\t\"roleInstance\":\"123123123123\",\n\t\"message\":\"Loading functions metadata\",\n\t\"category\":\"Host.Startup\",\n\t\"hostVersion\":\"X.XX.X.X\",\n\t\"hostInstanceId\":\"myInstance\",\n\t\"level\":\"Information\",\n\t\"levelId\":2,\n\t\"processId\":155,\n\t\"eventId\":3143,\n\t\"eventName\":\"FunctionMetadataManagerLoadingFunctionsMetadata\"\n\t}\n\t}"
	expectedLine2 := "{ \"time\": \"2023-03-08T12:06:47Z\",\n\t\"resourceId\": \"AZURE-FUNC-APP-2\",\n\t\"category\": \"FunctionAppLogs\",\n\t\"operationName\": \"Microsoft.Web/sites/functions/log\",\n\t\"level\": \"Informational\",\n\t\"location\": \"My Location\",\n\t\"properties\": {\n\t\"appName\":\"\",\n\t\"roleInstance\":\"123123123123\",\n\t\"message\":\"Loading functions metadata\",\n\t\"category\":\"Host.Startup\",\n\t\"hostVersion\":\"X.XX.X.X\",\n\t\"hostInstanceId\":\"myInstance\",\n\t\"level\":\"Information\",\n\t\"levelId\":2,\n\t\"processId\":155,\n\t\"eventId\":3143,\n\t\"eventName\":\"FunctionMetadataManagerLoadingFunctionsMetadata\"\n\t}\n\t}"
	assert.Equal(t, expectedLine1, removeCRLFIfWindows(entries[0].Line))
	assert.Equal(t, expectedLine2, removeCRLFIfWindows(entries[1].Line))

	assert.Equal(t, time.Date(2023, time.March, 8, 12, 6, 46, 0, time.UTC), entries[0].Timestamp)
	assert.Equal(t, time.Date(2023, time.March, 8, 12, 6, 47, 0, time.UTC), entries[1].Timestamp)
}

func Test_parseMessage_logic_app(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value: readFile(t, "testdata/logic_app_logs_message.json"),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 2)

	expectedLine1 := "{\n      \"time\": \"2023-03-17T08:44:02.8921579Z\",\n      \"workflowId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP\",\n      \"resourceId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP/RUNS/11111/TRIGGERS/MANUAL\",\n      \"category\": \"WorkflowRuntime\",\n      \"level\": \"Information\",\n      \"operationName\": \"Microsoft.Logic/workflows/workflowTriggerStarted\",\n      \"properties\": {\n        \"$schema\": \"2016-06-01\",\n        \"startTime\": \"2023-03-17T08:44:02.8358364Z\",\n        \"status\": \"Succeeded\",\n        \"fired\": true,\n        \"resource\": {\n          \"subscriptionId\": \"someSubscriptionId\",\n          \"resourceGroupName\": \"AzureLogsTesting\",\n          \"workflowId\": \"someWorkflowId\",\n          \"workflowName\": \"auzre-promtail-testing-app\",\n          \"runId\": \"someRunId\",\n          \"location\": \"eastus\",\n          \"triggerName\": \"manual\"\n        },\n        \"correlation\": {\n          \"clientTrackingId\": \"someClientTrackingId\"\n        },\n        \"api\": {}\n      },\n      \"location\": \"eastus\"\n    }"
	expectedLine2 := "{\n      \"time\": \"2023-03-17T08:44:03.2036497Z\",\n      \"workflowId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP\",\n      \"resourceId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP/RUNS/11111/TRIGGERS/MANUAL\",\n      \"category\": \"WorkflowRuntime\",\n      \"level\": \"Information\",\n      \"operationName\": \"Microsoft.Logic/workflows/workflowTriggerCompleted\",\n      \"properties\": {\n        \"$schema\": \"2016-06-01\",\n        \"startTime\": \"2023-03-17T08:44:02.8358364Z\",\n        \"endTime\": \"2023-03-17T08:44:02.8983217Z\",\n        \"status\": \"Succeeded\",\n        \"fired\": true,\n        \"resource\": {\n          \"subscriptionId\": \"someSubscriptionId\",\n          \"resourceGroupName\": \"AzureLogsTesting\",\n          \"workflowId\": \"someWorkflowId\",\n          \"workflowName\": \"auzre-promtail-testing-app\",\n          \"runId\": \"someRunId\",\n          \"location\": \"eastus\",\n          \"triggerName\": \"manual\"\n        },\n        \"correlation\": {\n          \"clientTrackingId\": \"someClientTrackingId\"\n        },\n        \"api\": {}\n      },\n      \"location\": \"eastus\"\n    }"
	assert.Equal(t, expectedLine1, removeCRLFIfWindows(entries[0].Line))
	assert.Equal(t, expectedLine2, removeCRLFIfWindows(entries[1].Line))

	assert.Equal(t, time.Date(2023, time.March, 17, 8, 44, 02, 892157900, time.UTC), entries[0].Timestamp)
	assert.Equal(t, time.Date(2023, time.March, 17, 8, 44, 03, 203649700, time.UTC), entries[1].Timestamp)
}

func Test_parseMessage_custom_payload_text(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_payload_text.txt"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 1)

	expectedLine := "Message with quotes \" `"
	assert.Equal(t, expectedLine, removeCRLFIfWindows(entries[0].Line))

	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[0].Timestamp)
}

func Test_parseMessage_custom_payload_text_error(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value: readFile(t, "testdata/custom_payload_text.txt"),
	}

	_, err := messageParser.Parse(message, nil, nil, true)
	assert.Error(t, err)
}

func Test_parseMessage_custom_payload_json(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_payload_json.json"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 1)

	expectedLine := `{"json":"I am valid json"}`
	assert.Equal(t, expectedLine, removeCRLFIfWindows(entries[0].Line))

	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[0].Timestamp)
}

func Test_parseMessage_custom_payload_json_with_records_string(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_payload_json_with_records_string.json"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 1)

	expectedLine := `{"records":"I am valid json"}`
	assert.Equal(t, expectedLine, removeCRLFIfWindows(entries[0].Line))

	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[0].Timestamp)
}

func Test_parseMessage_custom_payload_json_with_records_string_custom_payload_not_allowed(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value: readFile(t, "testdata/custom_payload_json_with_records_string.json"),
	}

	_, err := messageParser.Parse(message, nil, nil, true)
	assert.Error(t, err)
}

func Test_parseMessage_custom_payload_json_with_records_array(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_payload_json_with_records_array.json"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 3)

	expectedLine1 := `"I am valid json"`
	expectedLine2 := `"Me too"`
	expectedLine3 := "{\n    \"MyKey\": \"MyValue\"\n  }"
	assert.Equal(t, expectedLine1, removeCRLFIfWindows(entries[0].Line))
	assert.Equal(t, expectedLine2, removeCRLFIfWindows(entries[1].Line))
	assert.Equal(t, expectedLine3, removeCRLFIfWindows(entries[2].Line))

	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[0].Timestamp)
	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[1].Timestamp)
	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[2].Timestamp)
}

func Test_parseMessage_custom_payload_json_with_records_array_custom_payload_not_allowed(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_payload_json_with_records_array.json"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	_, err := messageParser.Parse(message, nil, nil, true)
	assert.Error(t, err)
}

func Test_parseMessage_message_with_invalid_time(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/message_with_invalid_time.json"),
		Timestamp: time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 1)

	expectedLine := "{\n      \"time\": \"SOME-ERROR-HERE-T08:44:02.8921579Z\",\n      \"category\": \"WorkflowRuntime\"\n    }"
	assert.Equal(t, expectedLine, removeCRLFIfWindows(entries[0].Line))

	assert.Equal(t, time.Date(2021, time.March, 17, 8, 44, 03, 0, time.UTC), entries[0].Timestamp)
}

func Test_parseMessage_relable_config(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value: readFile(t, "testdata/function_app_logs_message.txt"),
	}

	relableConfigs := []*relabel.Config{
		{
			SourceLabels:         model.LabelNames{"__azure_event_hubs_category"},
			Regex:                relabel.MustNewRegexp("(.*)"),
			TargetLabel:          "category",
			Replacement:          "$1",
			Action:               "replace",
			NameValidationScheme: model.LegacyValidation,
		},
	}

	entries, err := messageParser.Parse(message, nil, relableConfigs, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 2)

	assert.Equal(t, model.LabelSet{"category": "FunctionAppLogs"}, entries[0].Labels)
	assert.Equal(t, model.LabelSet{"category": "FunctionAppLogs"}, entries[1].Labels)
}

func replaceRule(target, separator string, sources ...model.LabelName) *relabel.Config {
	rule := relabel.DefaultRelabelConfig
	rule.SourceLabels = sources
	rule.Separator = separator
	rule.TargetLabel = target
	rule.NameValidationScheme = model.LegacyValidation
	return &rule
}

func TestParseRelabelTopicAndCategory(t *testing.T) {
	const topic = "__meta_kafka_topic"
	const category = "__azure_event_hubs_category"
	reported := replaceRule("_msg", " - ", topic, category)
	payload := readFile(t, "testdata/custom_message_and_logic_app_logs.json")

	for _, tc := range []struct {
		name, hub string
		rules     []*relabel.Config
		want      model.LabelValue
	}{
		{"first hub", "hub-a", []*relabel.Config{reported}, "hub-a - WorkflowRuntime"},
		{"second hub", "hub-b", []*relabel.Config{reported}, "hub-b - WorkflowRuntime"},
		{"empty topic", "", []*relabel.Config{reported}, " - WorkflowRuntime"},
		{"category first", "hub-a", []*relabel.Config{replaceRule("_msg", "/", category, topic)}, "WorkflowRuntime/hub-a"},
		{"temporary label", "hub-a", []*relabel.Config{
			replaceRule("__tmp_hub", "", topic),
			replaceRule("_msg", "+", "__tmp_hub", category),
		}, "hub-a+WorkflowRuntime"},
		{"public label", "hub-a", []*relabel.Config{
			replaceRule("hub", "", topic),
			replaceRule("_msg", " - ", "hub", category),
		}, "hub-a - WorkflowRuntime"},
		{"reuse temporary label", "hub-a", []*relabel.Config{
			replaceRule("__tmp_hub", "", topic),
			replaceRule("__tmp_hub", "/", category, "__tmp_hub"),
			replaceRule("_msg", "", "__tmp_hub"),
		}, "WorkflowRuntime/hub-a"},
		{"drop topic", "hub-a", []*relabel.Config{
			{Action: relabel.LabelDrop, Regex: relabel.MustNewRegexp(topic)},
			reported,
		}, " - WorkflowRuntime"},
		{"keep category", "hub-a", []*relabel.Config{
			{Action: relabel.LabelKeep, Regex: relabel.MustNewRegexp("job|" + category)},
			reported,
		}, " - WorkflowRuntime"},
		{"drop temporary label", "hub-a", []*relabel.Config{
			replaceRule("__tmp_hub", "", topic),
			{Action: relabel.LabelDrop, Regex: relabel.MustNewRegexp("__tmp_hub")},
			replaceRule("_msg", " - ", "__tmp_hub", category),
		}, " - WorkflowRuntime"},
		{"map topic", "hub-a", []*relabel.Config{
			{Action: relabel.LabelMap, Regex: relabel.MustNewRegexp(topic), Replacement: "__tmp_hub"},
			replaceRule("_msg", " - ", "__tmp_hub", category),
		}, "hub-a - WorkflowRuntime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := &sarama.ConsumerMessage{Topic: tc.hub, Value: payload}
			base := model.LabelSet{"job": "azure", "_msg": "original"}
			entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, base, tc.rules, true)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			assert.Equal(t, model.LabelSet{"job": "azure", "_msg": tc.want}, entries[0].Labels)
			// The custom record has no Azure resource log metadata.
			assert.Equal(t, model.LabelSet{"job": "azure", "_msg": "original"}, entries[1].Labels)
		})
	}
}

func TestParseRelabelMappedCategory(t *testing.T) {
	rules := []*relabel.Config{
		{Action: relabel.LabelMap, Regex: relabel.MustNewRegexp("__azure_event_hubs_(.*)"), Replacement: "$1"},
		replaceRule("kind", "", "category"),
	}
	message := &sarama.ConsumerMessage{Topic: "hub-a", Value: readFile(t, "testdata/custom_message_and_logic_app_logs.json")}
	entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, nil, rules, true)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, model.LabelSet{"category": "WorkflowRuntime", "kind": "WorkflowRuntime"}, entries[0].Labels)
	assert.Empty(t, entries[1].Labels)
}

func TestParseRelabelCategoryEqualsTopic(t *testing.T) {
	rules := []*relabel.Config{
		replaceRule("kind", "", "__meta_kafka_topic"),
		replaceRule("kind", "", "__azure_event_hubs_category"),
	}
	message := &sarama.ConsumerMessage{
		Topic: "WorkflowRuntime",
		Value: readFile(t, "testdata/custom_message_and_logic_app_logs.json"),
	}
	entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, nil, rules, true)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, model.LabelSet{"kind": "WorkflowRuntime"}, entries[0].Labels)
	assert.Empty(t, entries[1].Labels)
}

func TestParseRelabelClearTopic(t *testing.T) {
	const topic = "__meta_kafka_topic"
	const category = "__azure_event_hubs_category"
	for _, target := range []string{topic, "__tmp_hub"} {
		t.Run(target, func(t *testing.T) {
			var rules []*relabel.Config
			if target != topic {
				rules = append(rules, replaceRule(target, "", topic))
			}
			clearTopic := replaceRule(target, "", category)
			clearTopic.Regex = relabel.MustNewRegexp("WorkflowRuntime")
			clearTopic.Replacement = ""
			rules = append(rules, clearTopic, replaceRule("_msg", " - ", model.LabelName(target), category))

			message := &sarama.ConsumerMessage{Topic: "hub-a", Value: []byte(`{"records":[
				{"time":"2023-03-08T12:06:46Z","resourceId":"r","operationName":"op","category":"WorkflowRuntime"},
				{"time":"2023-03-08T12:06:47Z","resourceId":"r","operationName":"op","category":"FunctionAppLogs"}
			]}`)}
			entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, nil, rules, true)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			assert.Equal(t, model.LabelSet{"_msg": " - WorkflowRuntime"}, entries[0].Labels)
			assert.Equal(t, model.LabelSet{"_msg": "hub-a - FunctionAppLogs"}, entries[1].Labels)
		})
	}
}

func TestParseRelabelMissingSource(t *testing.T) {
	const category = "__azure_event_hubs_category"
	function := replaceRule("__tmp_function", "", category)
	function.Regex = relabel.MustNewRegexp("(FunctionAppLogs)")
	fallback := replaceRule("kind", "", "__tmp_function")
	fallback.Regex = relabel.MustNewRegexp("^$")
	fallback.Replacement = "other"
	rules := []*relabel.Config{replaceRule("kind", "", category), function, fallback}

	for _, tc := range []struct {
		file string
		want model.LabelValue
	}{
		{"logic_app_logs_message.json", "other"},
		{"function_app_logs_message.txt", "FunctionAppLogs"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			message := &sarama.ConsumerMessage{Topic: "hub-a", Value: readFile(t, "testdata/"+tc.file)}
			entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, nil, rules, true)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			for _, entry := range entries {
				assert.Equal(t, model.LabelSet{"kind": tc.want}, entry.Labels)
			}
		})
	}
}

func TestParsePreservesKafkaLabels(t *testing.T) {
	const topic = "__meta_kafka_topic"
	const partition = "__meta_kafka_partition"
	stream := replaceRule("stream", ";", topic, partition)
	stream.Regex = relabel.MustNewRegexp("(.+);(.*)")
	stream.Replacement = "$1:$2"
	nonEmpty := func(source model.LabelName) *relabel.Config {
		rule := replaceRule("stream", "", source)
		rule.Regex = relabel.MustNewRegexp("(.+)")
		return rule
	}
	combined := replaceRule("_msg", " - ", topic, "__azure_event_hubs_category")
	mapTopic := &relabel.Config{Action: relabel.LabelMap, Regex: relabel.MustNewRegexp(topic), Replacement: "stream"}
	message := &sarama.ConsumerMessage{
		Topic:     "hub-a",
		Partition: 7,
		Key:       []byte("tenant-42"),
		Offset:    11,
		Value:     readFile(t, "testdata/custom_message_and_logic_app_logs.json"),
	}

	for _, tc := range []struct {
		name   string
		rules  []*relabel.Config
		stream model.LabelValue
		extra  model.LabelSet
	}{
		{"partition", []*relabel.Config{stream}, "hub-a:7", nil},
		{"empty separator", []*relabel.Config{replaceRule("stream", "", topic, partition)}, "hub-a7", nil},
		{"message key overrides topic", []*relabel.Config{nonEmpty(topic), nonEmpty("__meta_kafka_message_key")}, "tenant-42", nil},
		{"message key overrides mapped topic", []*relabel.Config{mapTopic, nonEmpty("__meta_kafka_message_key")}, "tenant-42", nil},
		{"offset overrides topic", []*relabel.Config{nonEmpty(topic), nonEmpty("__meta_kafka_message_offset")}, "11", nil},
		{"partition and category", []*relabel.Config{combined, stream}, "hub-a:7", model.LabelSet{"_msg": "hub-a - WorkflowRuntime"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The Kafka target has already applied the discovery and message rules.
			base := model.LabelSet{"job": "azure", "stream": tc.stream}
			before := base.Clone()
			entries, err := (&AzureEventHubsTargetMessageParser{}).Parse(message, base, tc.rules, true)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			assert.Equal(t, before.Merge(tc.extra), entries[0].Labels)
			assert.Equal(t, before, entries[1].Labels)
			assert.Equal(t, before, base)
		})
	}
}

func Test_parseMessage_custom_message_and_logic_app_logs(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_message_and_logic_app_logs.json"),
		Timestamp: time.Date(2023, time.March, 17, 8, 44, 02, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 2)

	expectedLine1 := "{\n      \"time\": \"2023-03-17T08:44:02.8921579Z\",\n      \"workflowId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP\",\n      \"resourceId\": \"/WORKFLOWS/AUZRE-PROMTAIL-TESTING-APP/RUNS/11111/TRIGGERS/MANUAL\",\n      \"category\": \"WorkflowRuntime\",\n      \"level\": \"Information\",\n      \"operationName\": \"Microsoft.Logic/workflows/workflowTriggerStarted\",\n      \"properties\": {\n        \"$schema\": \"2016-06-01\",\n        \"startTime\": \"2023-03-17T08:44:02.8358364Z\",\n        \"status\": \"Succeeded\",\n        \"fired\": true,\n        \"resource\": {\n          \"subscriptionId\": \"someSubscriptionId\",\n          \"resourceGroupName\": \"AzureLogsTesting\",\n          \"workflowId\": \"someWorkflowId\",\n          \"workflowName\": \"auzre-promtail-testing-app\",\n          \"runId\": \"someRunId\",\n          \"location\": \"eastus\",\n          \"triggerName\": \"manual\"\n        },\n        \"correlation\": {\n          \"clientTrackingId\": \"someClientTrackingId\"\n        },\n        \"api\": {}\n      },\n      \"location\": \"eastus\"\n    }"
	expectedLine2 := "{\n      \"time\": \"2023-03-17T08:44:03.2036497Z\",\n      \"category\": \"MyCustomCategory\"\n    }"
	assert.Equal(t, expectedLine1, removeCRLFIfWindows(entries[0].Line))
	assert.Equal(t, expectedLine2, removeCRLFIfWindows(entries[1].Line))

	assert.Equal(t, time.Date(2023, time.March, 17, 8, 44, 2, 892157900, time.UTC), entries[0].Timestamp)
	assert.Equal(t, time.Date(2023, time.March, 17, 8, 44, 2, 0, time.UTC), entries[1].Timestamp)
}

func Test_parseMessage_custom_message_and_logic_app_logs_disallowCustomMessages(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/custom_message_and_logic_app_logs.json"),
		Timestamp: time.Date(2023, time.March, 17, 8, 44, 02, 0, time.UTC),
	}

	_, err := messageParser.Parse(message, nil, nil, true)
	assert.Error(t, err)
}

func Test_parseMessage_message_without_time_with_time_stamp(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/message_without_time_with_time_stamp.json"),
		Timestamp: time.Date(2023, time.March, 17, 8, 44, 02, 0, time.UTC),
	}

	entries, err := messageParser.Parse(message, nil, nil, true)
	assert.NoError(t, err)
	assert.Len(t, entries, 1)

	expectedLine1 := "{\n      \"timeStamp\": \"2024-09-18T00:45:09+00:00\",\n      \"resourceId\": \"/RESOURCE_ID\",\n      \"operationName\": \"ApplicationGatewayAccess\",\n      \"category\": \"ApplicationGatewayAccessLog\"\n    }"
	assert.Equal(t, expectedLine1, removeCRLFIfWindows(entries[0].Line))

	assert.Equal(t, time.Date(2024, time.September, 18, 00, 45, 9, 0, time.UTC), entries[0].Timestamp)
}

func Test_parseMessage_message_without_time_and_time_stamp(t *testing.T) {
	messageParser := &AzureEventHubsTargetMessageParser{
		DisallowCustomMessages: true,
	}

	message := &sarama.ConsumerMessage{
		Value:     readFile(t, "testdata/message_without_time_and_time_stamp.json"),
		Timestamp: time.Date(2023, time.March, 17, 8, 44, 02, 0, time.UTC),
	}

	_, err := messageParser.Parse(message, nil, nil, true)
	assert.EqualError(t, err, "required field or fields is empty")
}

func readFile(t *testing.T, filename string) []byte {
	data, err := os.ReadFile(filename)
	assert.NoError(t, err)
	return data
}

// removeCRLFIfWindows removes the \r during string comparison
func removeCRLFIfWindows(s string) string {
	if runtime.GOOS == "windows" {
		s = strings.ReplaceAll(s, "\r", "")
	}
	return s
}
