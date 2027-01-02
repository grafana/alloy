package alerts

import (
	"fmt"
	"time"

	"github.com/blang/semver/v4"
	"github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/common/kubernetes"
	"github.com/grafana/alloy/syntax/alloytypes"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
)

type Arguments struct {
	Address          string                  `alloy:"address,attr"`
	HTTPClientConfig config.HTTPClientConfig `alloy:",squash"`
	SyncInterval     time.Duration           `alloy:"sync_interval,attr,optional"`

	TemplateFiles map[string]string `alloy:"template_files,attr,optional"`
	GlobalConfig  alloytypes.Secret `alloy:"global_config,attr"`

	// AlertmanagerVersion is the version of the Alertmanager which the generated configuration is for.
	// Receiver fields which that version doesn't support are dropped from the configuration.
	AlertmanagerVersion string `alloy:"alertmanager_version,attr,optional"`

	AlertmanagerConfigSelector          kubernetes.LabelSelector `alloy:"alertmanagerconfig_selector,block,optional"`
	AlertmanagerConfigNamespaceSelector kubernetes.LabelSelector `alloy:"alertmanagerconfig_namespace_selector,block,optional"`

	AlertmanagerConfigMatcher AlertmanagerConfigMatcher `alloy:"alertmanagerconfig_matcher,block,optional"`
}

type AlertmanagerConfigMatcher struct {
	Strategy              string `alloy:"strategy,attr"`
	AlertmanagerNamespace string `alloy:"alertmanager_namespace,attr,optional"`
}

var DefaultArguments = Arguments{
	SyncInterval:        5 * time.Minute,
	HTTPClientConfig:    config.DefaultHTTPClientConfig,
	AlertmanagerVersion: "0.29.0",
	AlertmanagerConfigMatcher: AlertmanagerConfigMatcher{
		Strategy: string(monitoringv1.OnNamespaceConfigMatcherStrategyType),
	},
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = DefaultArguments
}

// Validate implements syntax.Validator.
func (args *Arguments) Validate() error {
	if _, err := semver.ParseTolerant(args.AlertmanagerVersion); err != nil {
		return fmt.Errorf("invalid alertmanager_version %q: %w", args.AlertmanagerVersion, err)
	}

	// We must explicitly Validate because HTTPClientConfig is squashed and it won't run otherwise
	return args.HTTPClientConfig.Validate()
}
