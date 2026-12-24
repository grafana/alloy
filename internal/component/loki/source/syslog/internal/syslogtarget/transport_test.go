package syslogtarget

import (
	"testing"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/stretchr/testify/require"

	scrapeconfig "github.com/grafana/alloy/internal/component/loki/source/syslog/config"
)

func TestConnectionLabelsNilAddr(t *testing.T) {
	transport := baseTransport{config: &scrapeconfig.SyslogTargetConfig{
		Labels: model.LabelSet{"job": "syslog"},
	}}

	got := transport.connectionLabels(nil, func(string) string {
		t.Fatal("unexpected hostname lookup without a remote address")
		return ""
	})
	require.Equal(t, labels.FromStrings("job", "syslog"), got)
}
