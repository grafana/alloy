package util

import (
	"testing"

	"github.com/stretchr/testify/require"
)

type NoSecretConfig struct {
	ValOne int    `yaml:"val_one,omitempty"`
	ValTwo string `yaml:"val_two,omitempty"`
}

func TestCompareEqualNoSecrets(t *testing.T) {
	s1 := NoSecretConfig{
		ValOne: 123,
		ValTwo: "456",
	}
	s2 := NoSecretConfig{
		ValOne: 123,
		ValTwo: "456",
	}
	require.True(t, CompareYAML(s1, s2))
}

func TestCompareNotEqualNoSecrets(t *testing.T) {
	s1 := NoSecretConfig{
		ValOne: 123,
		ValTwo: "321",
	}
	s2 := NoSecretConfig{
		ValOne: 123,
		ValTwo: "456",
	}
	require.False(t, CompareYAML(s1, s2))
}
