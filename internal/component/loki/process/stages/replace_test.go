package stages

import (
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/regexp"
	"github.com/grafana/alloy/syntax"
)

func TestReplaceStage(t *testing.T) {
	var (
		now                                     = time.Now()
		testReplaceLogLine                      = `11.11.11.11 - frank [25/Jan/2000:14:00:01 -0500] "GET /1986.js HTTP/1.1" 200 932 "-" "Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6"`
		testReplaceLogJSONLine                  = `{"time":"2019-01-01T01:00:00.000000001Z", "level": "info", "msg": "11.11.11.11 - \"POST /loki/api/push/ HTTP/1.1\" 200 932 \"-\" \"Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6\""}`
		testReplaceLogLineAdjacentCaptureGroups = `abc`
	)

	type testCase struct {
		name     string
		config   string
		entries  []Entry
		expected []Entry
	}

	tests := []testCase{
		{
			name: "successfully run a pipeline with 1 regex stage without source",
			config: `
			stage.replace {
				expression = "11.11.11.11 - (\\S+) .*"
				replace    = "dummy"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, `11.11.11.11 - dummy [25/Jan/2000:14:00:01 -0500] "GET /1986.js HTTP/1.1" 200 932 "-" "Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6"`, now),
			},
		},
		{
			name: "successfully run a pipeline with multi stage with",
			config: `
			stage.json {
				expressions = { "level" = "", "msg" = "" }
			}

			stage.replace {
				expression = "\\S+ - \"POST (\\S+) .*"
				source     = "msg"
				replace    = "/loki/api/v1/push/"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogJSONLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{
					"level": "info",
					"msg":   `11.11.11.11 - "POST /loki/api/v1/push/ HTTP/1.1" 200 932 "-" "Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6"`,
				}, model.LabelSet{}, testReplaceLogJSONLine, now),
			},
		},
		{
			name: "successfully run a pipeline with 1 regex stage with named captured group and with template and without source",
			config: `
			stage.replace {
				expression = "^(?P<ip>\\S+) (?P<identd>\\S+) (?P<user>\\S+) \\[(?P<timestamp>[\\w:/]+\\s[+\\-]\\d{4})\\] \"(?P<action>\\S+)\\s?(?P<path>\\S+)?\\s?(?P<protocol>\\S+)?\" (?P<status>\\d{3}|-) (\\d+|-)\\s?\"?(?P<referer>[^\"]*)\"?\\s?\"?(?P<useragent>[^\"]*)?\"?$"
				replace    = "{{ if eq .Value \"200\" }}{{ Replace .Value \"200\" \"HttpStatusOk\" -1 }}{{ else }}{{ .Value | ToUpper }}{{ end }}"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{
					"ip":        "11.11.11.11",
					"identd":    "-",
					"user":      "FRANK",
					"timestamp": "25/JAN/2000:14:00:01 -0500",
					"action":    "GET",
					"path":      "/1986.JS",
					"protocol":  "HTTP/1.1",
					"status":    "HttpStatusOk",
					"referer":   "-",
					"useragent": "MOZILLA/5.0 (WINDOWS; U; WINDOWS NT 5.1; DE; RV:1.9.1.7) GECKO/20091221 FIREFOX/3.5.7 GTB6",
				}, model.LabelSet{}, `11.11.11.11 - FRANK [25/JAN/2000:14:00:01 -0500] "GET /1986.JS HTTP/1.1" HttpStatusOk 932 "-" "MOZILLA/5.0 (WINDOWS; U; WINDOWS NT 5.1; DE; RV:1.9.1.7) GECKO/20091221 FIREFOX/3.5.7 GTB6"`, now),
			},
		},
		{
			name: "successfully run a pipeline with 1 regex stage with nested captured groups and with template and without source",
			config: `
			stage.replace {
				expression = "(?P<ip_user>^(?P<ip>\\S+) (?P<identd>\\S+) (?P<user>\\S+)) \\[(?P<timestamp>[\\w:/]+\\s[+\\-]\\d{4})\\] \"(?P<action_path>(?P<action>\\S+)\\s?(?P<path>\\S+)?)\\s?(?P<protocol>\\S+)?\" (?P<status>\\d{3}|-) (\\d+|-)\\s?\"?(?P<referer>[^\"]*)\"?\\s?\"?(?P<useragent>[^\"]*)?\"?$"
				replace    = "{{ if eq .Value \"200\" }}{{ Replace .Value \"200\" \"HttpStatusOk\" -1 }}{{ else }}{{ .Value | ToUpper }}{{ end }}"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{
					"ip_user":     "11.11.11.11 - FRANK",
					"action_path": "GET /1986.JS",
					"ip":          "11.11.11.11",
					"identd":      "-",
					"user":        "FRANK",
					"timestamp":   "25/JAN/2000:14:00:01 -0500",
					"action":      "GET",
					"path":        "/1986.JS",
					"protocol":    "HTTP/1.1",
					"status":      "HttpStatusOk",
					"referer":     "-",
					"useragent":   "MOZILLA/5.0 (WINDOWS; U; WINDOWS NT 5.1; DE; RV:1.9.1.7) GECKO/20091221 FIREFOX/3.5.7 GTB6",
				}, model.LabelSet{}, `11.11.11.11 - FRANK [25/JAN/2000:14:00:01 -0500] "GET /1986.JS HTTP/1.1" HttpStatusOk 932 "-" "MOZILLA/5.0 (WINDOWS; U; WINDOWS NT 5.1; DE; RV:1.9.1.7) GECKO/20091221 FIREFOX/3.5.7 GTB6"`, now),
			},
		},
		{
			name: "successfully run a pipeline with 1 regex stage with template and without source",
			config: `
			stage.replace {
				expression = "^(\\S+) (\\S+) (\\S+) \\[([\\w:/]+\\s[+\\-]\\d{4})\\] \"(\\S+)\\s?(\\S+)?\\s?(\\S+)?\" (\\d{3}|-) (\\d+|-)\\s?\"?([^\"]*)\"?\\s?\"?([^\"]*)?\"?$"
				replace    = "{{ if eq .Value \"200\" }}{{ Replace .Value \"200\" \"HttpStatusOk\" -1 }}{{ else }}{{ .Value | ToUpper }}{{ end }}"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, `11.11.11.11 - FRANK [25/JAN/2000:14:00:01 -0500] "GET /1986.JS HTTP/1.1" HttpStatusOk 932 "-" "MOZILLA/5.0 (WINDOWS; U; WINDOWS NT 5.1; DE; RV:1.9.1.7) GECKO/20091221 FIREFOX/3.5.7 GTB6"`, now),
			},
		},
		{
			name: "successfully run a pipeline with empty replace value",
			config: `
			stage.replace {
				expression = "11.11.11.11 - (\\S+\\s)"
				replace    = ""
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLine, now),
			},
			expected: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, `11.11.11.11 - [25/Jan/2000:14:00:01 -0500] "GET /1986.js HTTP/1.1" 200 932 "-" "Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6"`, now),
			},
		},
		{
			name: "successfully run a pipeline with adjacent capture groups",
			config: `
			stage.replace {
				expression = "(a|b|c)"
				replace    = ""
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, testReplaceLogLineAdjacentCaptureGroups, now),
			},
			expected: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, ``, now),
			},
		},
		{
			name: "unmatched optional named capture group",
			config: `
			stage.replace {
				expression = "(?P<prefix>foo-)?(?P<value>\\S+)"
				replace    = "{{ .Value | ToUpper }}"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, `bar`, now),
			},
			expected: []Entry{
				newEntry(map[string]any{
					"value": "BAR",
				}, model.LabelSet{}, `BAR`, now),
			},
		},
		{
			name: "multiple matches with named capture group extracts first match",
			config: `
			stage.replace {
				expression = "(?P<word>\\w+)"
				replace    = "{{ .Value | ToUpper }}"
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, `foo bar`, now),
			},
			expected: []Entry{
				newEntry(map[string]any{
					"word": "FOO",
				}, model.LabelSet{}, `FOO BAR`, now),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			runPipelineTest(t, loadConfig(tt.config), tt.entries, tt.expected)
		})
	}
}

func TestUnmarshalReplaceConfig(t *testing.T) {
	type testCase struct {
		name      string
		cfg       string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "valid without source",
			cfg: `
				expression = "(?P<ts>[0-9]+).*"
				replace    = "test"
			`,
		},
		{
			name: "valid with source",
			cfg: `
				expression = "(?P<ts>[0-9]+).*"
				source     = "log"
				replace    = "test"
			`,
		},
		{
			name: "empty expression",
			cfg: `
				expression = ""
			`,
			expectErr: true,
		},
		{
			name: "missing expression",
			cfg: `
				replace = "test"
			`,
			expectErr: true,
		},
		{
			name: "invalid expression",
			cfg: `
				expression = "(?P<ts[0-9]+).*"
				replace    = "test"
			`,
			expectErr: true,
		},
		{
			name: "invalid template",
			cfg: `
				expression = "(?P<ts>[0-9]+).*"
				replace    = "{{ .Value"
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg ReplaceConfig
			err := syntax.Unmarshal([]byte(tt.cfg), &cfg)
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func BenchmarkReplaceStage(b *testing.B) {
	const apacheLine = `11.11.11.11 - frank [25/Jan/2000:14:00:01 -0500] "GET /1986.js HTTP/1.1" 200 932 "-" "Mozilla/5.0 (Windows; U; Windows NT 5.1; de; rv:1.9.1.7) Gecko/20091221 Firefox/3.5.7 GTB6"`

	tests := []struct {
		name       string
		expression string
		replace    string
		line       string
	}{
		{
			name:       "no match",
			expression: `(\d{3}-\d{2}-\d{4})`,
			replace:    "***",
			line:       apacheLine,
		},
		{
			name:       "single match",
			expression: `(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})`,
			replace:    "***",
			line:       apacheLine,
		},
		{
			name:       "named capture groups",
			expression: "^(?P<ip>\\S+) (?P<identd>\\S+) (?P<user>\\S+) \\[(?P<timestamp>[\\w:/]+\\s[+\\-]\\d{4})\\] \"(?P<action>\\S+)\\s?(?P<path>\\S+)?\\s?(?P<protocol>\\S+)?\" (?P<status>\\d{3}|-) (\\d+|-)\\s?\"?(?P<referer>[^\"]*)\"?\\s?\"?(?P<useragent>[^\"]*)?\"?$",
			replace:    "{{ .Value | ToUpper }}",
			line:       apacheLine,
		},
	}

	for _, tt := range tests {
		b.Run(tt.name, func(b *testing.B) {
			cfg := ReplaceConfig{
				Expression: *regexp.MustCompile(tt.expression),
				Replace:    Template(tt.replace),
			}

			batch := loki.NewBatch()
			batch.Add(loki.NewStream(model.LabelSet{}, push.Entry{
				Timestamp: time.Now(),
				Line:      tt.line,
			}))

			runPipelineBenchmark(b, []StageConfig{{ReplaceConfig: &cfg}}, []loki.Batch{batch})
		})
	}
}
