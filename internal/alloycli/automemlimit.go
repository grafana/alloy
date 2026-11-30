package alloycli

import (
	"os"
	"strings"

	"github.com/KimMachineGun/automemlimit/memlimit"
)

// experimentsEnv is the environment variable that older versions of
// automemlimit read. Version 1 no longer reads it.
const experimentsEnv = "AUTOMEMLIMIT_EXPERIMENT"

// providerFromEnv adds the system memory provider as a fallback to base when
// the AUTOMEMLIMIT_EXPERIMENT variable enables "system". Alloy applies the
// variable itself to keep the documented behavior.
func providerFromEnv(base memlimit.Provider) memlimit.Provider {
	return withSystemFallback(base, os.Getenv(experimentsEnv))
}

// withSystemFallback parses a comma-separated list of experiments. Names are
// trimmed. Unknown names are ignored. The name "none" clears the experiments
// that came before it.
func withSystemFallback(base memlimit.Provider, experiments string) memlimit.Provider {
	system := false
	for _, name := range strings.Split(experiments, ",") {
		switch strings.TrimSpace(name) {
		case "system":
			system = true
		case "none":
			system = false
		}
	}
	if system {
		return memlimit.ApplyFallback(base, memlimit.FromSystem)
	}
	return base
}
