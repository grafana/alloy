package convert_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
	"github.com/grafana/alloy/internal/component/otelcol/exporter/loki/internal/convert"
	"github.com/grafana/alloy/internal/component/otelcol/processor/processortest"
	"github.com/grafana/alloy/internal/util"
)

func TestConsumeLogs(t *testing.T) {
	maxTestedLogEntries := 2

	tests := []struct {
		testName        string
		inputLogJson    string
		expectedEntries []loki.Entry
	}{
		{
			testName: "LabelHint",
			inputLogJson: `{
				"resourceLogs": [{
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "12345" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							},
							{
								"key": "loki.attribute.labels",
								"value": { "stringValue": "attr.1" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"attr_1":   model.LabelValue("12345"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
		{
			testName: "NoLabelHint",
			inputLogJson: `{
				"resourceLogs": [{
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "12345" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.1":"12345","attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
		{
			testName: "ScopeAttributeWhenResourceAttributeHasSameName",
			inputLogJson: `{
				"resourceLogs": [{
					"resource": {
						"attributes": [{
							"key": "attr.1",
							"value": { "stringValue": "77777" }
						}]
					},
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "11111" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							},
							{
								"key": "loki.attribute.labels",
								"value": { "stringValue": "attr.1" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"attr_1":   model.LabelValue("11111"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
		{
			testName: "ResourceAttributeWhenScopeAttributeHasSameName",
			inputLogJson: `{
				"resourceLogs": [{
					"resource": {
						"attributes": [{
							"key": "attr.1",
							"value": { "stringValue": "77777" }
						}]
					},
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "11111" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							},
							{
								"key": "loki.resource.labels",
								"value": { "stringValue": "attr.1" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"attr_1":   model.LabelValue("77777"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
		{
			testName: "ResourceAttributeOnly",
			inputLogJson: `{
				"resourceLogs": [{
					"resource": {
						"attributes": [{
							"key": "attr.1",
							"value": { "stringValue": "77777" }
						}]
					},
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							},
							{
								"key": "loki.resource.labels",
								"value": { "stringValue": "attr.1" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"attr_1":   model.LabelValue("77777"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
		{
			testName: "MultipleLogs",
			inputLogJson: `{
				"resourceLogs": [{
					"scopeLogs": [{
						"log_records": [{
							"timeUnixNano": "1581452773000000111",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "12345" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							}]
						}]
					},
					{
						"log_records": [{
							"timeUnixNano": "1581452773000000211",
							"severityNumber": 9,
							"severityText": "Info",
							"name": "logA",
							"body": { "stringValue": "Another AUTH log message" },
							"attributes": [{
								"key": "attr.1",
								"value": { "stringValue": "12345" }
							},
							{
								"key": "attr.2",
								"value": { "stringValue": "fake_token" }
							}]
						}]
					}]
				}]
			}`,
			expectedEntries: []loki.Entry{
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000111)),
						Line:               `{"body":"AUTH log message","severity":"Info","attributes":{"attr.1":"12345","attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
				{
					Labels: map[model.LabelName]model.LabelValue{
						"exporter": model.LabelValue("OTLP"),
						"level":    model.LabelValue("INFO"),
					},
					Entry: push.Entry{
						Timestamp:          time.Unix(0, int64(1581452773000000211)),
						Line:               `{"body":"Another AUTH log message","severity":"Info","attributes":{"attr.1":"12345","attr.2":"fake_token"}}`,
						StructuredMetadata: nil,
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.testName, func(t *testing.T) {
			logger := util.TestAlloyLogger(t)
			promReg := prometheus.NewRegistry()
			receiver := loki.NewLogsReceiver(loki.WithChannel(make(chan loki.Entry, maxTestedLogEntries)))

			converter := convert.New(logger.Slog(), promReg, []loki.LogsReceiver{receiver})

			ctx := t.Context()

			log := processortest.CreateTestLogs(tc.inputLogJson)

			require.NoError(t, converter.ConsumeLogs(ctx, log))
			ctx.Done()
			close(receiver.Chan())

			receivedEntries := 0
			for _, expectedEntry := range tc.expectedEntries {
				for entry := range receiver.Chan() {
					compareLokiEntries(t, &expectedEntry, &entry)
					receivedEntries += 1
					break
				}
			}
			require.Equal(t, receivedEntries, len(tc.expectedEntries))
		})
	}
}

func TestConsumeLogsCanceledContextReleasesLock(t *testing.T) {
	logger := util.TestAlloyLogger(t)
	// The receiver has no reader, so ConsumeLogs blocks until the context ends.
	receiver := loki.NewLogsReceiver(loki.WithChannel(make(chan loki.Entry)))
	converter := convert.New(logger.Slog(), prometheus.NewRegistry(), []loki.LogsReceiver{receiver})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	log := processortest.CreateTestLogs(`{
		"resourceLogs": [{
			"scopeLogs": [{
				"log_records": [{
					"timeUnixNano": "1581452773000000111",
					"body": { "stringValue": "log message" }
				}]
			}]
		}]
	}`)
	require.NoError(t, converter.ConsumeLogs(ctx, log))

	done := make(chan struct{})
	go func() {
		converter.UpdateFanout(nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("UpdateFanout blocked after ConsumeLogs returned on a canceled context")
	}
}

// Compare two loki entries by converting them to json strings.
func compareLokiEntries(t *testing.T, expectedEntry, actualEntry *loki.Entry) {
	expectedStream := entryToStream(expectedEntry)
	expectedBuf, err := json.Marshal(expectedStream)
	require.NoError(t, err)

	actualStream := entryToStream(actualEntry)
	actualBuf, err := json.Marshal(actualStream)
	require.NoError(t, err)

	require.JSONEq(t, string(expectedBuf), string(actualBuf))
}

// Convert loki entry to a loki stream.
func entryToStream(entry *loki.Entry) push.Stream {
	return push.Stream{
		Labels: entry.Labels.String(),
		Entries: []push.Entry{
			entry.Entry,
		},
	}
}

// TestUpdateOptions checks that the converter uses the options it's given.
// lokiotlp tests the conversion itself.
func TestUpdateOptions(t *testing.T) {
	in := loki.Entry{
		Labels: model.LabelSet{"job": "app"},
		Entry: push.Entry{
			Timestamp:          time.Unix(1700000000, 42).UTC(),
			Line:               "hello",
			StructuredMetadata: push.LabelsAdapter{{Name: "pod", Value: "p1"}},
		},
	}

	receiver := loki.NewLogsReceiver(loki.WithChannel(make(chan loki.Entry, 1)))
	converter := convert.New(util.TestAlloyLogger(t).Slog(), prometheus.NewRegistry(), []loki.LogsReceiver{receiver})
	converter.UpdateOptions(lokiotlp.RoundTripEntries)

	require.NoError(t, converter.ConsumeLogs(t.Context(), lokiotlp.RoundTripLogs.EntryToLogs(in.Labels, in.Entry)))
	out := <-receiver.Chan()
	out.Timestamp = out.Timestamp.UTC() // Only the instant is sent to Loki.
	require.Equal(t, in, out)
}
