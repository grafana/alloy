package parser

// This code is copied from Promtail (https://github.com/grafana/loki/commit/2e62abbf47c47041027baf240722b3d76e7bd9a3). The parser package is used to
// enable parsing entries from Azure Event Hubs  entries and forward them
// to other loki components.

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/IBM/sarama"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"

	"github.com/grafana/alloy/internal/component/common/loki"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/loki/pkg/push"
)

type azureMonitorResourceLogs struct {
	Records []json.RawMessage `json:"records"`
}

// validate check if message contains records
func (l azureMonitorResourceLogs) validate() error {
	if len(l.Records) == 0 {
		return errors.New("records are empty")
	}

	return nil
}

// azureMonitorResourceLog used to unmarshal common schema for Azure resource logs
// https://learn.microsoft.com/en-us/azure/azure-monitor/essentials/resource-logs-schema
type azureMonitorResourceLog struct {
	Time string `json:"time"`
	// Some logs have `time` field, some have `timeStamp` field : https://github.com/grafana/loki/issues/14176
	TimeStamp     string `json:"timeStamp"`
	Category      string `json:"category"`
	ResourceID    string `json:"resourceId"`
	OperationName string `json:"operationName"`
}

// validate check if fields marked as required by schema for Azure resource log are not empty
func (l azureMonitorResourceLog) validate() error {
	valid := l.isTimeOrTimeStampFieldSet() &&
		len(l.Category) != 0 &&
		len(l.ResourceID) != 0 &&
		len(l.OperationName) != 0

	if !valid {
		return errors.New("required field or fields is empty")
	}

	return nil
}

func (l azureMonitorResourceLog) isTimeOrTimeStampFieldSet() bool {
	return len(l.Time) != 0 || len(l.TimeStamp) != 0
}

// getTime returns time from `time` or `timeStamp` field. If both fields are set, `time` is used. If both fields are empty, error is returned.
func (l azureMonitorResourceLog) getTime() (time.Time, error) {
	if len(l.Time) == 0 && len(l.TimeStamp) == 0 {
		var t time.Time
		return t, errors.New("time and timeStamp fields are empty")
	}

	if len(l.Time) != 0 {
		t, err := time.Parse(time.RFC3339, l.Time)
		if err != nil {
			return t, err
		}

		return t.UTC(), nil
	}

	t, err := time.Parse(time.RFC3339, l.TimeStamp)
	if err != nil {
		return t, err
	}

	return t.UTC(), nil
}

type AzureEventHubsTargetMessageParser struct {
	DisallowCustomMessages bool
}

func (e *AzureEventHubsTargetMessageParser) Parse(message *sarama.ConsumerMessage, labelSet model.LabelSet, relabels []*relabel.Config, useIncomingTimestamp bool) ([]loki.Entry, error) {
	messageTime := time.Now()
	if useIncomingTimestamp {
		messageTime = message.Timestamp
	}

	data, err := e.tryUnmarshal(message.Value)
	if err == nil {
		err = data.validate()
	}

	if err != nil {
		if e.DisallowCustomMessages {
			return []loki.Entry{}, err
		}

		return []loki.Entry{e.entryWithCustomPayload(message.Value, labelSet, messageTime)}, nil
	}

	return e.processRecords(message.Topic, labelSet, relabels, useIncomingTimestamp, data.Records, messageTime)
}

// tryUnmarshal tries to unmarshal raw message data, in case of error tries to fix it and unmarshal fixed data.
// If both attempts fail, return the initial unmarshal error.
func (e *AzureEventHubsTargetMessageParser) tryUnmarshal(message []byte) (*azureMonitorResourceLogs, error) {
	data := &azureMonitorResourceLogs{}
	err := json.Unmarshal(message, data)
	if err == nil {
		return data, nil
	}

	// try fix json as mentioned here:
	// https://learn.microsoft.com/en-us/answers/questions/1001797/invalid-json-logs-produced-for-function-apps?fbclid=IwAR3pK8Nj60GFBtKemqwfpiZyf3rerjowPH_j_qIuNrw_uLDesYvC4mTkfgs
	body := bytes.ReplaceAll(message, []byte(`'`), []byte(`"`))
	if json.Unmarshal(body, data) != nil {
		// return original error
		return nil, err
	}

	return data, nil
}

func (e *AzureEventHubsTargetMessageParser) entryWithCustomPayload(body []byte, lset model.LabelSet, messageTime time.Time) loki.Entry {
	return loki.NewEntry(lset, push.Entry{
		Timestamp: messageTime,
		Line:      string(body),
	})
}

// processRecords handles the case when message is a valid json with a key `records`. It can be either a custom payload or a resource log.
func (e *AzureEventHubsTargetMessageParser) processRecords(topic string, labelSet model.LabelSet, relabels []*relabel.Config, useIncomingTimestamp bool, records []json.RawMessage, messageTime time.Time) ([]loki.Entry, error) {
	result := make([]loki.Entry, 0, len(records))
	for _, m := range records {
		entry, err := e.parseRecord(m, topic, labelSet, relabels, useIncomingTimestamp, messageTime)
		if err != nil {
			return nil, err
		}
		result = append(result, entry)
	}

	return result, nil
}

// parseRecord parses a single value from the "records" in the original message.
// It can also handle a case when the record contains custom data and doesn't match the schema for Azure resource logs.
func (e *AzureEventHubsTargetMessageParser) parseRecord(record []byte, topic string, lset model.LabelSet, relabelConfig []*relabel.Config, useIncomingTimestamp bool, messageTime time.Time) (loki.Entry, error) {
	logRecord := &azureMonitorResourceLog{}
	err := json.Unmarshal(record, logRecord)
	if err == nil {
		err = logRecord.validate()
	}

	if err != nil {
		if e.DisallowCustomMessages {
			return loki.Entry{}, err
		}

		return e.entryWithCustomPayload(record, lset, messageTime), nil
	}

	logLabels := e.getLabels(topic, logRecord.Category, relabelConfig)

	return loki.NewEntry(lset.Merge(logLabels), push.Entry{
		Timestamp: e.getTime(messageTime, useIncomingTimestamp, logRecord),
		Line:      string(record),
	}), nil
}

func (e *AzureEventHubsTargetMessageParser) getTime(messageTime time.Time, useIncomingTimestamp bool, logRecord *azureMonitorResourceLog) time.Time {
	if !useIncomingTimestamp || !logRecord.isTimeOrTimeStampFieldSet() {
		return messageTime
	}

	recordTime, err := logRecord.getTime()
	if err != nil {
		return messageTime
	}

	return recordTime
}

func (e *AzureEventHubsTargetMessageParser) getLabels(topic, category string, rules []*relabel.Config) model.LabelSet {
	if len(rules) == 0 {
		return nil
	}

	const topicLabel = "__meta_kafka_topic"
	lb := &recordLabels{
		Builder:   labels.NewBuilder(labels.FromStrings(topicLabel, topic, "__azure_event_hubs_category", category)),
		topicOnly: map[string]bool{topicLabel: true},
	}
	for _, rule := range rules {
		if !lb.process(rule) {
			return nil
		}
	}

	resultLabels := make(model.LabelSet)
	lb.Builder.Range(func(lbl labels.Label) {
		// Kafka already applied topic-only rules with the target and message metadata.
		if lb.topicOnly[lbl.Name] || strings.HasPrefix(lbl.Name, "__") {
			return
		}
		// ignore invalid labels
		// TODO: add support for different validation schemes.
		//nolint:staticcheck
		if !model.LabelName(lbl.Name).IsValid() || !model.LabelValue(lbl.Value).IsValid() {
			return
		}
		resultLabels[model.LabelName(lbl.Name)] = model.LabelValue(lbl.Value)
	})

	return resultLabels
}

// recordLabels tracks which labels came solely from the topic. A record rule
// can write the same value to the same label, so comparing values isn't enough.
type recordLabels struct {
	*labels.Builder
	topicOnly map[string]bool
	fromTopic bool
}

func (b *recordLabels) Set(name, value string) {
	b.Builder.Set(name, value)
	b.topicOnly[name] = b.fromTopic && value != ""
}

func (b *recordLabels) Del(names ...string) {
	b.Builder.Del(names...)
	for _, name := range names {
		delete(b.topicOnly, name)
	}
}

func (b *recordLabels) Range(f func(string, string)) {
	// A labelmap copies the origin of each individual source label.
	origins := maps.Clone(b.topicOnly)
	b.Builder.Range(func(l labels.Label) {
		b.fromTopic = origins[l.Name]
		f(l.Name, l.Value)
	})
}

func (b *recordLabels) process(rule *relabel.Config) bool {
	sources := make([]string, len(rule.SourceLabels))
	var usesRecord, missingKafka bool
	var hubInputs int
	for i, source := range rule.SourceLabels {
		name := string(source)
		sources[i] = name
		switch {
		case b.topicOnly[name]:
			hubInputs++
		case b.Get(name) != "":
			usesRecord = true
		case strings.HasPrefix(name, "__meta_kafka_"):
			missingKafka = true
		}
	}

	// Build topic aliases only with complete inputs. Keep ordinary record
	// rules even when a source is missing, since it can still match ^$.
	b.fromTopic = !usesRecord && (hubInputs > 0 || missingKafka)
	if b.fromTopic && (rule.TargetLabel == "" || hubInputs != len(sources)) {
		return true
	}

	// Alloy's relabeler accepts a LabelBuilder so we can observe each write.
	return alloy_relabel.ProcessBuilder(b, &alloy_relabel.Config{
		SourceLabels: sources,
		Separator:    rule.Separator,
		Regex:        alloy_relabel.Regexp{Regexp: rule.Regex.Regexp},
		Modulus:      rule.Modulus,
		TargetLabel:  rule.TargetLabel,
		Replacement:  rule.Replacement,
		Action:       alloy_relabel.Action(rule.Action),
	})
}
