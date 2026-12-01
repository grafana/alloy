package loki

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

func TestArguments(t *testing.T) {
	syntaxtest.TestDecode(t, []syntaxtest.Case[Arguments]{
		{
			Name:   "defaults",
			Config: `forward_to = []`,
			Expected: Arguments{
				ForwardTo:            []loki.LogsReceiver{},
				DefaultLabelsEnabled: DefaultLabelsEnabled{Exporter: true, Job: true, Instance: true, Level: true},
			},
		},
		{
			Name: "every setting",
			Config: `
				forward_to          = []
				structured_metadata = true

				default_labels_enabled {
					exporter = false
					job      = false
					instance = false
					level    = false
				}
			`,
			Expected: Arguments{
				ForwardTo:          []loki.LogsReceiver{},
				StructuredMetadata: true,
			},
		},
		{
			Name:   "missing forward_to",
			Config: `structured_metadata = true`,
			Error:  `missing required attribute "forward_to"`,
		},
	})
}

func TestEntryOptions(t *testing.T) {
	var defaults Arguments
	defaults.SetToDefault()
	require.Equal(t, lokiotlp.EntryOptions{
		DefaultLabelsEnabled: map[string]bool{"exporter": true, "job": true, "instance": true, "level": true},
	}, defaults.entryOptions(), "the defaults keep today's behavior")

	require.Equal(t, lokiotlp.EntryOptions{
		DefaultLabelsEnabled: lokiotlp.NoDefaultLabels(),
		StructuredMetadata:   true,
	}, Arguments{StructuredMetadata: true}.entryOptions())
}
