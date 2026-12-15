package metric

import (
	"errors"
	"fmt"
	"time"
)

// CommonConfig holds the fields shared by all metric types.
type CommonConfig struct {
	Name        string        `alloy:"name,attr"`
	Description string        `alloy:"description,attr,optional"`
	Source      string        `alloy:"source,attr,optional"`
	Prefix      string        `alloy:"prefix,attr,optional"`
	MaxIdle     time.Duration `alloy:"max_idle_duration,attr,optional"`
	Value       string        `alloy:"value,attr,optional"`
}

func (c *CommonConfig) SetToDefault() {
	*c = CommonConfig{
		MaxIdle: 5 * time.Minute,
	}
}

func (c *CommonConfig) Validate() error {
	if c.Name == "" {
		return errors.New("name must not be empty")
	}

	if c.MaxIdle < 1*time.Second {
		return fmt.Errorf("max_idle_duration must be greater or equal than 1s")
	}
	return nil
}
