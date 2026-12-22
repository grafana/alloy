package stages

import (
	"context"
	"errors"
	"log/slog"
	"reflect"

	"github.com/jmespath-community/go-jmespath"
	json "github.com/json-iterator/go"

	"github.com/grafana/alloy/internal/component/common/regexp"
	"github.com/grafana/alloy/syntax"
)

// JSONConfig represents a JSON Stage configuration
type JSONConfig struct {
	Expressions   JMESExpressions `alloy:"expressions,attr,optional"`
	Regex         regexp.Regexp   `alloy:"regex,attr,optional"`
	Source        *string         `alloy:"source,attr,optional"`
	DropMalformed bool            `alloy:"drop_malformed,attr,optional"`
}

var _ syntax.Validator = (*JSONConfig)(nil)

func (c *JSONConfig) Validate() error {
	if len(c.Expressions) == 0 && c.Regex.IsEmpty() {
		return errors.New("JMES expressions or regex is required")
	}

	if c.Source != nil && *c.Source == "" {
		return errors.New("empty source")
	}

	return nil
}

var _ entryProcessor = (*jsonStage)(nil)

// newJSONStage creates a new json pipeline stage from a config.
func newJSONStage(cfg JSONConfig, opts stageOpts) *jsonStage {
	// Expressions are validated during unmarshal.
	expressions, _ := cfg.Expressions.compile()
	return &jsonStage{
		next:        opts.next,
		cfg:         &cfg,
		hasRegex:    !cfg.Regex.IsEmpty(),
		expressions: expressions,
		logger:      opts.slogger.With("stage", "json"),
	}
}

// jsonStage sets extracted data using JMESPath expressions
type jsonStage struct {
	next        nextFn
	cfg         *JSONConfig
	hasRegex    bool
	expressions map[string]jmespath.JMESPath
	logger      *slog.Logger
}

func (j *jsonStage) process(ctx context.Context, entries []Entry) error {
	var dst int
	for _, e := range entries {
		e, drop := j.processEntry(e)
		if drop {
			continue
		}
		entries[dst] = e
		dst++
	}

	if dst == 0 {
		return nil
	}

	return j.next(ctx, entries[:dst])
}

func (j *jsonStage) processEntry(e Entry) (Entry, bool) {
	// If a source key is provided, the json stage should process it
	// from the extracted map, otherwise should fall back to the line.
	input := e.Line

	if j.cfg.Source != nil {
		source := *j.cfg.Source
		if _, ok := e.Extracted[source]; !ok {
			if debugEnabled(j.logger) {
				j.logger.Debug("source does not exist in the set of extracted values", "source", *j.cfg.Source)
			}
			return e, false
		}

		value, err := getString(e.Extracted[source])
		if err != nil {
			if debugEnabled(j.logger) {
				j.logger.Debug("failed to convert source value to string", "source", *j.cfg.Source, "err", err, "type", reflect.TypeOf(e.Extracted[source]))
			}
			return e, false
		}

		input = value
	}

	var data map[string]any

	if err := json.Unmarshal([]byte(input), &data); err != nil {
		if debugEnabled(j.logger) {
			j.logger.Debug("failed to unmarshal log line", "err", err)
		}
		return e, j.cfg.DropMalformed
	}

	for name, expr := range j.expressions {
		rawResult, err := expr.Search(data)
		if err != nil {
			if debugEnabled(j.logger) {
				j.logger.Debug("failed to search JMES expression", "err", err)
			}
			continue
		}
		value, ok := j.simplifyType(rawResult)
		if ok {
			e.Extracted[name] = value
		}
	}
	if j.hasRegex {
		for key, rawValue := range data {
			if j.cfg.Regex.MatchString(key) {
				value, ok := j.simplifyType(rawValue)
				if ok {
					e.Extracted[key] = value
				}
			}
		}
	}
	if debugEnabled(j.logger) {
		j.logger.Debug("extracted data debug in json stage", "extracted_data", e.Extracted)
	}
	return e, false
}

// simplifyType returns the value if it's a simple type (string, number, bool),
// otherwise, it returns it as a JSON string. If unsuccessful, the second return value is false.
func (j *jsonStage) simplifyType(value any) (any, bool) {
	switch value.(type) {
	case float64:
		return value, true
	case string:
		return value, true
	case bool:
		return value, true
	case nil:
		return nil, true
	default:
		// If the value wasn't a string or a number, marshal it back to json
		jm, err := json.Marshal(value)
		if err != nil {
			if debugEnabled(j.logger) {
				j.logger.Debug("failed to marshal complex type back to string", "err", err)
				return nil, false
			}
		}
		return string(jm), true
	}
}
