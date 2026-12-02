package buffer

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/alecthomas/units"
	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/common/logql"
	"github.com/grafana/alloy/internal/component/common/loki"
)

const (
	// DefaultPartitionLabel is the reserved label whose value selects the
	// partition an entry is retained in.
	DefaultPartitionLabel = "__buffer_partition__"

	// ReplayedMetadataName is the structured metadata name that marks a
	// replayed entry. Its value is the partition the entry was replayed from.
	ReplayedMetadataName = "__adaptive_logs_replayed__"

	// minPartitionBytes keeps max_bytes large enough to hold a few segments.
	minPartitionBytes = units.MiB
)

// partitionNameRe restricts partition names to values that are safe to use
// as a directory name.
var partitionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Arguments holds values which are used to configure the loki.buffer
// component.
type Arguments struct {
	ForwardTo       []loki.LogsReceiver   `alloy:"forward_to,attr"`
	PartitionLabel  string                `alloy:"partition_label,attr,optional"`
	BlockOnOverflow bool                  `alloy:"block_on_overflow,attr,optional"`
	ReplayRateLimit units.Base2Bytes      `alloy:"replay_rate_limit,attr,optional"`
	ReplayMaxBytes  units.Base2Bytes      `alloy:"replay_max_bytes,attr,optional"`
	Partitions      []PartitionArguments  `alloy:"partition,block,optional"`
	Activations     []ActivationArguments `alloy:"active,block,optional"`
}

// PartitionArguments configures a single ring buffer.
type PartitionArguments struct {
	Name     string           `alloy:"name,attr"`
	MaxBytes units.Base2Bytes `alloy:"max_bytes,attr,optional"`
	MaxAge   time.Duration    `alloy:"max_age,attr,optional"`
	Lookback time.Duration    `alloy:"lookback,attr,optional"`
}

// ActivationArguments asks the component to replay buffered entries that
// match Selector. From and Until identify the activation; Until also bounds
// how long matching entries are not retained.
type ActivationArguments struct {
	Selector logql.Selector `alloy:"selector,attr"`
	From     time.Time      `alloy:"from,attr"`
	Until    time.Time      `alloy:"until,attr"`
}

// DefaultArguments holds the default settings for loki.buffer.
var DefaultArguments = Arguments{
	PartitionLabel:  DefaultPartitionLabel,
	BlockOnOverflow: true,
	ReplayRateLimit: units.MiB,
	ReplayMaxBytes:  256 * units.MiB,
}

// DefaultPartitionArguments holds the default settings for a partition block.
var DefaultPartitionArguments = PartitionArguments{
	MaxBytes: 64 * units.MiB,
	MaxAge:   time.Hour,
	Lookback: 15 * time.Minute,
}

// SetToDefault implements syntax.Defaulter.
func (a *Arguments) SetToDefault() {
	*a = DefaultArguments
}

// Validate implements syntax.Validator.
func (a *Arguments) Validate() error {
	if !model.LegacyValidation.IsValidLabelName(a.PartitionLabel) {
		return fmt.Errorf("partition_label %q is not a valid label name", a.PartitionLabel)
	}
	if a.ReplayRateLimit <= 0 {
		return errors.New("replay_rate_limit must be greater than 0")
	}
	if a.ReplayMaxBytes <= 0 {
		return errors.New("replay_max_bytes must be greater than 0")
	}

	seen := make(map[string]struct{}, len(a.Partitions))
	for _, p := range a.Partitions {
		if _, ok := seen[p.Name]; ok {
			return fmt.Errorf("partition %q is defined more than once", p.Name)
		}
		seen[p.Name] = struct{}{}
	}

	for _, act := range a.Activations {
		if !act.Until.After(act.From) {
			return fmt.Errorf("active block for selector %s: until must be after from", selectorString(act.Selector))
		}
	}
	return nil
}

// SetToDefault implements syntax.Defaulter.
func (p *PartitionArguments) SetToDefault() {
	*p = DefaultPartitionArguments
}

// Validate implements syntax.Validator.
func (p *PartitionArguments) Validate() error {
	if !partitionNameRe.MatchString(p.Name) {
		return fmt.Errorf("partition name %q must match %s", p.Name, partitionNameRe)
	}
	if p.MaxBytes < minPartitionBytes {
		return fmt.Errorf("partition %q: max_bytes must be at least %s", p.Name, minPartitionBytes)
	}
	if p.MaxAge <= 0 {
		return fmt.Errorf("partition %q: max_age must be greater than 0", p.Name)
	}
	if p.Lookback <= 0 || p.Lookback > p.MaxAge {
		return fmt.Errorf("partition %q: lookback must be greater than 0 and at most max_age", p.Name)
	}
	return nil
}

// selectorString returns the selector as it was written in the config.
func selectorString(s logql.Selector) string {
	b, _ := s.MarshalText()
	return string(b)
}
