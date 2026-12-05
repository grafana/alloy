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

	// ActivationMetadataName is the structured metadata name that carries the
	// id of the activation an entry was replayed or forwarded for.
	ActivationMetadataName = "__adaptive_logs_activation__"

	// minPartitionBytes keeps max_bytes large enough to hold a few segments.
	minPartitionBytes = units.MiB
)

var (
	// partitionNameRe restricts partition names to values that are safe to
	// use as a directory name.
	partitionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

	// activationIDRe restricts activation ids to values that are safe to use
	// as a metric label value and in structured metadata.
	activationIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

// Arguments holds values which are used to configure the loki.buffer
// component.
type Arguments struct {
	ForwardTo           []loki.LogsReceiver   `alloy:"forward_to,attr"`
	PartitionLabel      string                `alloy:"partition_label,attr,optional"`
	BlockOnOverflow     bool                  `alloy:"block_on_overflow,attr,optional"`
	ReplayRateLimit     units.Base2Bytes      `alloy:"replay_rate_limit,attr,optional"`
	ReplayMaxBytes      units.Base2Bytes      `alloy:"replay_max_bytes,attr,optional"`
	ForwardDrainTimeout time.Duration         `alloy:"forward_drain_timeout,attr,optional"`
	Partitions          []PartitionArguments  `alloy:"partition,block,optional"`
	Activations         []ActivationArguments `alloy:"active,block,optional"`
}

// PartitionArguments configures a single ring buffer.
type PartitionArguments struct {
	Name     string           `alloy:"name,attr"`
	MaxBytes units.Base2Bytes `alloy:"max_bytes,attr,optional"`
	MaxAge   time.Duration    `alloy:"max_age,attr,optional"`
	Lookback time.Duration    `alloy:"lookback,attr,optional"`
}

// ActivationArguments asks the component to replay buffered entries that
// match Selector. Selector and From identify the activation; Until bounds how
// long matching entries are forwarded instead of retained. ID names the
// activation in metrics and in the structured metadata of the entries sent
// for it. Partitions limits the activation to the named partitions; nil means
// all of them.
type ActivationArguments struct {
	Selector   logql.Selector `alloy:"selector,attr"`
	From       time.Time      `alloy:"from,attr"`
	Until      time.Time      `alloy:"until,attr"`
	ID         string         `alloy:"id,attr,optional"`
	Partitions []string       `alloy:"partitions,attr,optional"`
}

// DefaultArguments holds the default settings for loki.buffer.
var DefaultArguments = Arguments{
	PartitionLabel:      DefaultPartitionLabel,
	BlockOnOverflow:     true,
	ReplayRateLimit:     units.MiB,
	ReplayMaxBytes:      256 * units.MiB,
	ForwardDrainTimeout: 5 * time.Second,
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
	if a.ForwardDrainTimeout < 0 {
		return errors.New("forward_drain_timeout must not be negative")
	}

	seen := make(map[string]struct{}, len(a.Partitions))
	for _, p := range a.Partitions {
		if _, ok := seen[p.Name]; ok {
			return fmt.Errorf("partition %q is defined more than once", p.Name)
		}
		seen[p.Name] = struct{}{}
	}

	ids := make(map[string]struct{}, len(a.Activations))
	identities := make(map[string]struct{}, len(a.Activations))
	for _, act := range a.Activations {
		if !act.Until.After(act.From) {
			return fmt.Errorf("active block for selector %s: until must be after from", selectorString(act.Selector))
		}
		if _, ok := identities[identityKey(act)]; ok {
			return fmt.Errorf("active blocks for selector %s with the same from are defined more than once", selectorString(act.Selector))
		}
		identities[identityKey(act)] = struct{}{}
		if act.ID != "" {
			if !activationIDRe.MatchString(act.ID) {
				return fmt.Errorf("active block for selector %s: id %q must match %s", selectorString(act.Selector), act.ID, activationIDRe)
			}
			if _, ok := ids[act.ID]; ok {
				return fmt.Errorf("active block id %q is used more than once", act.ID)
			}
			ids[act.ID] = struct{}{}
		}
		// An empty list would read as "all partitions" if it was allowed.
		if act.Partitions != nil && len(act.Partitions) == 0 {
			return fmt.Errorf("active block for selector %s: partitions must not be empty; leave it out to use every partition", selectorString(act.Selector))
		}
		for _, name := range act.Partitions {
			if _, ok := seen[name]; !ok {
				return fmt.Errorf("active block for selector %s: partition %q isn't configured", selectorString(act.Selector), name)
			}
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
