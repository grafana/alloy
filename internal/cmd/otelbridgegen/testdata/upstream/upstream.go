// Package upstream is a stand-in for an upstream collector receiver.
package upstream

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"
)

type Config struct {
	Name    string        `mapstructure:"name"`
	Timeout time.Duration `mapstructure:"timeout"`
	Limit   uint32        `mapstructure:"limit"`
	Ratio   float64       `mapstructure:"ratio"`
	Enabled bool          `mapstructure:"enabled"`
	Mode    Mode          `mapstructure:"mode"`
	Cache   *Cache        `mapstructure:"cache"`
}

// Mode is a named upstream type, which Alloy exposes as a string.
type Mode string

type Cache struct {
	Size int `mapstructure:"size"`
}

// NewFactory returns a real receiver factory, so generated code compiles against it.
func NewFactory() receiver.Factory {
	return receiver.NewFactory(component.MustNewType("fixture"), createDefaultConfig,
		receiver.WithLogs(func(context.Context, receiver.Settings, component.Config, consumer.Logs) (receiver.Logs, error) {
			return nil, errors.New("the fixture receiver doesn't run")
		}, component.StabilityLevelDevelopment))
}

func createDefaultConfig() component.Config {
	return &Config{Name: "default", Timeout: time.Second, Limit: 10, Mode: "fast"}
}
