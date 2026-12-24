package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/blang/semver/v4"
	"sigs.k8s.io/yaml"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	promListers_v1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/client/listers/monitoring/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	coreListers "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"

	"github.com/grafana/alloy/internal/component/common/kubernetes"
	"github.com/grafana/alloy/internal/mimir/alertmanager"
	mimirClient "github.com/grafana/alloy/internal/mimir/client"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/syncbuffer"
	"github.com/grafana/alloy/syntax"
)

type fakeMimirClient struct {
	alertMgrConfigsMut sync.RWMutex
	alertMgrConfig     alertmanager.Config
	templateFiles      map[string]string
}

var _ mimirClient.AlertmanagerInterface = &fakeMimirClient{}

func newFakeMimirClient() *fakeMimirClient {
	return &fakeMimirClient{}
}

func (m *fakeMimirClient) CreateAlertmanagerConfigs(ctx context.Context, conf *alertmanager.Config, templateFiles map[string]string) error {
	m.alertMgrConfigsMut.Lock()
	defer m.alertMgrConfigsMut.Unlock()
	// These are just shallow copies, but it should be sufficient.
	m.alertMgrConfig = *conf
	m.templateFiles = templateFiles
	return nil
}

func (m *fakeMimirClient) getAlertmanagerConfig() alertmanager.Config {
	m.alertMgrConfigsMut.RLock()
	defer m.alertMgrConfigsMut.RUnlock()
	return m.alertMgrConfig
}

func convertToAlertmanagerType(t *testing.T, alertmanagerConf string) alertmanager.Config {
	cfg, err := alertmanager.Unmarshal([]byte(alertmanagerConf))
	assert.NoError(t, err)
	return *cfg
}

// createTestLoggerWithBuffer creates a logger that writes to a thread-safe buffer for testing
func createTestLoggerWithBuffer(t *testing.T) (*slog.Logger, *syncbuffer.Buffer) {
	t.Helper()

	logBuffer := &syncbuffer.Buffer{}
	logger := slog.New(slog.NewTextHandler(logBuffer, nil))
	logger = logger.With(
		"test", t.Name(),
	)

	return logger, logBuffer
}

func TestEventLoop(t *testing.T) {
	emptyCfg := "templates: []\n"

	baseCfg := `
global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
receivers:
- name: "null"
templates: []`

	amConfCrd1 := `apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: alertmgr-config1
  namespace: %s
  labels: %s
spec:
  route:
    receiver: "null"
    routes:
    - receiver: myamc
      continue: true
  receivers:
  - name: "null"
  - name: myamc
    webhookConfigs:
    - url: http://test.url
      httpConfig:
        followRedirects: true
    slackConfigs:
    - apiURL:
        key: api-url
        name: "s-receiver-api-url"
      actions:
      - type: type
        text: text
        name: my-action
        confirm:
          text: text
      fields:
      - title: title
        value: value`

	amConfCrd1_mynamespace := fmt.Sprintf(amConfCrd1, "mynamespace", "")
	amConfCrd1_mynamespace_alloyLabel := fmt.Sprintf(amConfCrd1, "mynamespace", `{alloy: "yes"}`)

	amConfCrd2 := `apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: alertmgr-config2
  namespace: %s
spec:
  route:
    receiver: "null"
    routes:
    - receiver: 'database-pager'
      groupWait: 10s
      matchers:
      - name: service
        value: webapp
  receivers:
  - name: "null"
  - name: "database-pager"`

	// updateMessage needs Alertmanager 0.32.0 or later.
	amConfCrdUpdateMessage := `apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: alertmgr-config-update-message
  namespace: mynamespace
spec:
  route:
    receiver: slack
  receivers:
  - name: slack
    slackConfigs:
    - apiURL:
        key: bot-api-url
        name: "s-receiver-api-url"
      updateMessage: true`

	final_amConf_updateMessage := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: mynamespace/alertmgr-config-update-message/slack
    matchers:
    - namespace="mynamespace"
    continue: true
receivers:
- name: "null"
- name: mynamespace/alertmgr-config-update-message/slack
  slack_configs:
  - api_url: https://slack.com/api/chat.postMessage%s
templates: []`

	final_amConf_updateMessage_dropped := fmt.Sprintf(final_amConf_updateMessage, "")
	final_amConf_updateMessage_kept := fmt.Sprintf(final_amConf_updateMessage, "\n    update_message: true")

	amConfCrd2_mynamespace := fmt.Sprintf(amConfCrd2, "mynamespace")
	amConfCrd2_myOtherNamespace := fmt.Sprintf(amConfCrd2, "myOtherNamespace")

	final_amConf_1 := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: mynamespace/alertmgr-config1/null
    matchers:
    - namespace="mynamespace"
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config1/myamc
      continue: true
receivers:
- name: "null"
- name: mynamespace/alertmgr-config1/null
- name: mynamespace/alertmgr-config1/myamc
  slack_configs:
  - api_url: https://val1.com
    fields:
    - title: title
      value: value
    actions:
    - type: type
      text: text
      name: my-action
      confirm:
        text: text
  webhook_configs:
  - http_config:
      follow_redirects: true
    url: http://test.url
templates: []`

	final_amConf_1_and_2 := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: mynamespace/alertmgr-config1/null
    matchers:
    - namespace="mynamespace"
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config1/myamc
      continue: true
  - receiver: mynamespace/alertmgr-config2/null
    matchers:
    - namespace="mynamespace"
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config2/database-pager
      matchers:
      - "service=\"webapp\""
      group_wait: 10s
receivers:
- name: "null"
- name: mynamespace/alertmgr-config1/null
- name: mynamespace/alertmgr-config1/myamc
  slack_configs:
  - api_url: https://val1.com
    fields:
    - title: title
      value: value
    actions:
    - type: type
      text: text
      name: my-action
      confirm:
        text: text
  webhook_configs:
  - http_config:
      follow_redirects: true
    url: http://test.url
- name: mynamespace/alertmgr-config2/null
- name: mynamespace/alertmgr-config2/database-pager
templates: []`

	final_amConf_1_and_2_other_namespace := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: myOtherNamespace/alertmgr-config2/null
    matchers:
    - namespace="myOtherNamespace"
    continue: true
    routes:
    - receiver: myOtherNamespace/alertmgr-config2/database-pager
      matchers:
      - "service=\"webapp\""
      group_wait: 10s
  - receiver: mynamespace/alertmgr-config1/null
    matchers:
    - namespace="mynamespace"
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config1/myamc
      continue: true
receivers:
- name: "null"
- name: myOtherNamespace/alertmgr-config2/null
- name: myOtherNamespace/alertmgr-config2/database-pager
- name: mynamespace/alertmgr-config1/null
- name: mynamespace/alertmgr-config1/myamc
  slack_configs:
  - api_url: https://val1.com
    fields:
    - title: title
      value: value
    actions:
    - type: type
      text: text
      name: my-action
      confirm:
        text: text
  webhook_configs:
  - http_config:
      follow_redirects: true
    url: http://test.url
templates: []`

	final_amConf_1_and_2_matcher_none := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: myOtherNamespace/alertmgr-config2/null
    continue: true
    routes:
    - receiver: myOtherNamespace/alertmgr-config2/database-pager
      matchers:
      - "service=\"webapp\""
      group_wait: 10s
  - receiver: mynamespace/alertmgr-config1/null
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config1/myamc
      continue: true
receivers:
- name: "null"
- name: myOtherNamespace/alertmgr-config2/null
- name: myOtherNamespace/alertmgr-config2/database-pager
- name: mynamespace/alertmgr-config1/null
- name: mynamespace/alertmgr-config1/myamc
  slack_configs:
  - api_url: https://val1.com
    fields:
    - title: title
      value: value
    actions:
    - type: type
      text: text
      name: my-action
      confirm:
        text: text
  webhook_configs:
  - http_config:
      follow_redirects: true
    url: http://test.url
templates: []`

	final_amConf_1_and_2_matcher_on_namespace_except_for_alertmanager_namespace := `global:
  resolve_timeout: 5m
  http_config:
    follow_redirects: true
    enable_http2: true
  smtp_hello: localhost
  smtp_require_tls: true
route:
  receiver: "null"
  routes:
  - receiver: myOtherNamespace/alertmgr-config2/null
    matchers:
    - namespace="myOtherNamespace"
    continue: true
    routes:
    - receiver: myOtherNamespace/alertmgr-config2/database-pager
      matchers:
      - "service=\"webapp\""
      group_wait: 10s
  - receiver: mynamespace/alertmgr-config1/null
    continue: true
    routes:
    - receiver: mynamespace/alertmgr-config1/myamc
      continue: true
receivers:
- name: "null"
- name: myOtherNamespace/alertmgr-config2/null
- name: myOtherNamespace/alertmgr-config2/database-pager
- name: mynamespace/alertmgr-config1/null
- name: mynamespace/alertmgr-config1/myamc
  slack_configs:
  - api_url: https://val1.com
    fields:
    - title: title
      value: value
    actions:
    - type: type
      text: text
      name: my-action
      confirm:
        text: text
  webhook_configs:
  - http_config:
      follow_redirects: true
    url: http://test.url
templates: []`

	tests := []struct {
		name                string
		baseCfgStr          string
		matcherStrategy     monitoringv1.AlertmanagerConfigMatcherStrategy
		alertmanagerVersion string // Defaults to DefaultArguments.AlertmanagerVersion
		amConfig            []string
		namespaceSelector   string
		cfgSelector         string
		want                string
		expectLogMessage    string // Expected error log message to check for
	}{
		{
			name:       "No AlertmanagerConfig CRDs",
			baseCfgStr: baseCfg,
			amConfig:   []string{},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want: baseCfg,
		},
		{
			name:       "2 AlertmanagerConfig CRDs",
			baseCfgStr: baseCfg,
			amConfig: []string{
				amConfCrd1_mynamespace,
				amConfCrd2_mynamespace,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want: final_amConf_1_and_2,
		},
		{
			name:       "2 AlertmanagerConfig CRDs - with NoneConfigMatcherStrategy",
			baseCfgStr: baseCfg,
			amConfig: []string{
				amConfCrd1_mynamespace,
				amConfCrd2_myOtherNamespace,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "None",
			},
			want: final_amConf_1_and_2_matcher_none,
		},
		{
			name:       "2 AlertmanagerConfig CRDs and no base config",
			baseCfgStr: "",
			amConfig: []string{
				amConfCrd1_mynamespace,
				amConfCrd2_mynamespace,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want:             emptyCfg,
			expectLogMessage: "failed to initialize from global AlertmangerConfig",
		},
		{
			name:       "2 AlertmanagerConfig CRDs - 1 in another namespace",
			baseCfgStr: baseCfg,
			amConfig: []string{
				amConfCrd1_mynamespace,
				amConfCrd2_myOtherNamespace,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want: final_amConf_1_and_2_other_namespace,
		},
		{
			name:       "2 AlertmanagerConfig CRDs - with OnNamespaceExceptForAlertmanagerNamespace",
			baseCfgStr: baseCfg,
			amConfig: []string{
				amConfCrd1_mynamespace,
				amConfCrd2_myOtherNamespace,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespaceExceptForAlertmanagerNamespace",
			},
			want: final_amConf_1_and_2_matcher_on_namespace_except_for_alertmanager_namespace,
		},
		{
			name:       "With selectors",
			baseCfgStr: baseCfg,
			amConfig: []string{
				amConfCrd1_mynamespace_alloyLabel,
				amConfCrd2_mynamespace,
			},
			namespaceSelector: `
		match_labels = {
			alloy = "yes",
		}`,
			cfgSelector: `
		match_labels = {
			alloy = "yes",
		}`,
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want: final_amConf_1,
		},
		{
			name:       "1 invalid AlertmanagerConfig CRD",
			baseCfgStr: baseCfg,
			amConfig: []string{
				`apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: alertmgr-config3
  # This config should be in a namespace which
  # mimir.alerts.kubernetes is not watching.
  namespace: mynamespace
  labels:
    alloy: "yes"
spec:
  route:
    receiver: "null"
    routes:
    - receiver: team-X-mails
      matchers:
      - service=~"foo1|foo2|baz"
  receivers:
  - name: "null"
  - name: "team-X-mails"
    emailConfigs:
    - to: 'team-X+alerts@example.org'`,
			},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want:             baseCfg,
			expectLogMessage: "got an invalid AlertmanagerConfig CRD from Kubernetes",
		},
		{
			name:       "Field unsupported by the default Alertmanager version is dropped",
			baseCfgStr: baseCfg,
			amConfig:   []string{amConfCrdUpdateMessage},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			want:             final_amConf_updateMessage_dropped,
			expectLogMessage: "'update_message' supported in Alertmanager >= 0.32.0 only",
		},
		{
			name:       "Field supported by a newer Alertmanager version is kept",
			baseCfgStr: baseCfg,
			amConfig:   []string{amConfCrdUpdateMessage},
			matcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
				Type: "OnNamespace",
			},
			alertmanagerVersion: "0.32.0",
			want:                final_amConf_updateMessage_kept,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nsIndexer := testNamespaceIndexer()
			amConfigsIndexer := testAmConfigsIndexer()

			mimirClient := newFakeMimirClient()

			ns := &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: "mynamespace",
					UID:  types.UID("33f8860c-bd06-4c0d-a0b1-a114d6b9937b"),
					Labels: map[string]string{
						"alloy": "yes",
					},
				},
			}
			ns_other := &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: "myOtherNamespace",
				},
			}

			namespaceSelector := labels.Everything()
			if tt.namespaceSelector != "" {
				namespaceSelector = convertStringToSelector(t, tt.namespaceSelector)
			}

			cfgSelector := labels.Everything()
			if tt.cfgSelector != "" {
				cfgSelector = convertStringToSelector(t, tt.cfgSelector)
			}

			alertmanagerVersion := DefaultArguments.AlertmanagerVersion
			if tt.alertmanagerVersion != "" {
				alertmanagerVersion = tt.alertmanagerVersion
			}

			// Create logger with buffer to capture log messages
			var testLogger *slog.Logger
			var logBuffer *syncbuffer.Buffer
			if tt.expectLogMessage != "" {
				testLogger, logBuffer = createTestLoggerWithBuffer(t)
			} else {
				testLogger = util.TestAlloyLogger(t).Slog()
			}

			c := fake.NewClientset(
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "s-receiver-api-url",
						Namespace: "mynamespace",
					},
					Data: map[string][]byte{
						"api-url":     []byte("https://val1.com"),
						"bot-api-url": []byte("https://slack.com/api/chat.postMessage"),
					},
				},
			)
			processor := &eventProcessor{
				queue:                 workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[kubernetes.Event]()),
				stopChan:              make(chan struct{}),
				health:                &fakeHealthReporter{},
				mimirClient:           mimirClient,
				baseCfg:               convertToAlertmanagerType(t, tt.baseCfgStr),
				namespaceLister:       coreListers.NewNamespaceLister(nsIndexer),
				cfgLister:             promListers_v1alpha1.NewAlertmanagerConfigLister(amConfigsIndexer),
				namespaceSelector:     namespaceSelector,
				matcherStrategy:       tt.matcherStrategy.Type,
				alertmanagerNamespace: ns.Name,
				alertmanagerVersion:   semver.MustParse(alertmanagerVersion),
				cfgSelector:           cfgSelector,
				metrics:               newMetrics(),
				logger:                testLogger,
				kclient:               c,
			}

			ctx := t.Context()

			// Do an initial sync of the Mimir ruler state before starting the event processing loop.
			processor.enqueueSyncMimir()

			go processor.run(ctx)
			defer processor.stop()

			eventHandler := kubernetes.NewQueuedEventHandler(processor.logger, processor.queue)

			// Add the namespaces to kubernetes
			require.NoError(t, nsIndexer.Add(ns))
			require.NoError(t, nsIndexer.Add(ns_other))

			// Add AlertmanagerConfigs to kubernetes
			for _, amConfigStr := range tt.amConfig {
				var amConfig monitoringv1alpha1.AlertmanagerConfig
				err := yaml.Unmarshal([]byte(amConfigStr), &amConfig)
				assert.NoError(t, err)

				require.NoError(t, amConfigsIndexer.Add(&amConfig))
				eventHandler.OnAdd(&amConfig, false)
			}

			// Wait for the configs to be added to mimir
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				actual, err := mimirClient.getAlertmanagerConfig().String()
				require.NoError(c, err)
				require.YAMLEq(c, tt.want, actual, "want", tt.want, "actual", actual)
			}, 10*time.Second, 100*time.Millisecond)

			// Check for expected log messages if specified
			if tt.expectLogMessage != "" && logBuffer != nil {
				require.EventuallyWithT(t, func(c *assert.CollectT) {
					logOutput := logBuffer.String()
					require.Contains(c, logOutput, tt.expectLogMessage,
						"Expected log message not found in output: %s", logOutput)
				}, 5*time.Second, 100*time.Millisecond)
			}

			// TODO: Check the component health
		})
	}
}

func convertStringToSelector(t *testing.T, labelSelector string) labels.Selector {
	var alloySelector kubernetes.LabelSelector
	err := syntax.Unmarshal([]byte(labelSelector), &alloySelector)
	assert.NoError(t, err)

	selector, err := kubernetes.ConvertSelectorToListOptions(alloySelector)
	assert.NoError(t, err)
	return selector
}

func testAmConfigsIndexer() cache.Indexer {
	amConfigsIndexer := cache.NewIndexer(
		cache.DeletionHandlingMetaNamespaceKeyFunc,
		cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc},
	)
	return amConfigsIndexer
}

func testNamespaceIndexer() cache.Indexer {
	nsIndexer := cache.NewIndexer(
		cache.DeletionHandlingMetaNamespaceKeyFunc,
		cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc},
	)
	return nsIndexer
}

func TestReconcileReadsUpdatedSecret(t *testing.T) {
	amConfigStr := `apiVersion: monitoring.coreos.com/v1alpha1
kind: AlertmanagerConfig
metadata:
  name: alertmgr-config1
  namespace: mynamespace
spec:
  route:
    receiver: myamc
  receivers:
  - name: myamc
    slackConfigs:
    - apiURL:
        key: api-url
        name: s-receiver-api-url`

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "mynamespace"}}
	nsIndexer := testNamespaceIndexer()
	require.NoError(t, nsIndexer.Add(ns))

	var amConfig monitoringv1alpha1.AlertmanagerConfig
	require.NoError(t, yaml.Unmarshal([]byte(amConfigStr), &amConfig))
	amConfigsIndexer := testAmConfigsIndexer()
	require.NoError(t, amConfigsIndexer.Add(&amConfig))

	// The Secret starts without the key the AlertmanagerConfig references.
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s-receiver-api-url", Namespace: "mynamespace"},
		Data:       map[string][]byte{},
	}
	c := fake.NewClientset(secret)

	mimirClient := newFakeMimirClient()
	processor := &eventProcessor{
		mimirClient:         mimirClient,
		baseCfg:             convertToAlertmanagerType(t, "route:\n  receiver: \"null\"\nreceivers:\n- name: \"null\"\n"),
		namespaceLister:     coreListers.NewNamespaceLister(nsIndexer),
		cfgLister:           promListers_v1alpha1.NewAlertmanagerConfigLister(amConfigsIndexer),
		namespaceSelector:   labels.Everything(),
		cfgSelector:         labels.Everything(),
		matcherStrategy:     monitoringv1.OnNamespaceConfigMatcherStrategyType,
		alertmanagerVersion: semver.MustParse(DefaultArguments.AlertmanagerVersion),
		metrics:             newMetrics(),
		logger:              util.TestAlloyLogger(t).Slog(),
		kclient:             c,
	}

	updateSecret := func(url string) {
		secret.Data = map[string][]byte{"api-url": []byte(url)}
		_, err := c.CoreV1().Secrets("mynamespace").Update(t.Context(), secret, metav1.UpdateOptions{})
		require.NoError(t, err)
	}

	mimirConfig := func() string {
		cfg, err := mimirClient.getAlertmanagerConfig().String()
		require.NoError(t, err)
		return cfg
	}

	err := processor.reconcileState(t.Context())
	require.ErrorContains(t, err, `key "api-url" in secret "s-receiver-api-url" not found`)

	// Adding the missing key must be picked up by the next reconcile.
	updateSecret("https://val1.com")
	require.NoError(t, processor.reconcileState(t.Context()))
	require.Contains(t, mimirConfig(), "api_url: https://val1.com")

	// So must changing its value.
	updateSecret("https://val2.com")
	require.NoError(t, processor.reconcileState(t.Context()))
	require.Contains(t, mimirConfig(), "api_url: https://val2.com")
	require.NotContains(t, mimirConfig(), "val1")
}
