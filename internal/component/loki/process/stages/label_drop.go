package stages

import (
	"context"
	"errors"

	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/syntax"
)

// LabelDropConfig contains the slice of labels to be dropped.
type LabelDropConfig struct {
	Values []string `alloy:"values,attr"`
}

var _ syntax.Validator = (*LabelDropConfig)(nil)

func (l *LabelDropConfig) Validate() error {
	if len(l.Values) < 1 {
		return errors.New("values must contain at least one label name")
	}

	return nil
}

var _ entryProcessor = (*labelDropStage)(nil)

func newLabelDropStage(config LabelDropConfig, opts stageOpts) *labelDropStage {
	return &labelDropStage{
		next:   opts.next,
		config: config,
	}
}

type labelDropStage struct {
	next   nextFn
	config LabelDropConfig
}

func (l *labelDropStage) process(ctx context.Context, entries []Entry) error {
	for _, e := range entries {
		for _, label := range l.config.Values {
			delete(e.Labels, model.LabelName(label))
		}
	}
	return l.next(ctx, entries)
}
