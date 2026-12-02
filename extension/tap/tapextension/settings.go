package tapextension

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/grafana/alloy/extension/tap/internal/tap"
)

// settings is what the two files say.
type settings struct {
	// endpoint is where to send. Empty means there is no session: the tap is off.
	endpoint   string
	processors []tap.Processor
	// raw is the file's content, to tell whether anything changed.
	raw string
}

// sessionFile is the content of the session file: where to send, and what to
// record. The session writes it, and the user can edit the processors.
type sessionFile struct {
	Endpoint string `yaml:"endpoint"`
	// Processors are the settings of collector processors, by name.
	Processors map[string]map[string]any `yaml:"processors"`
}

// readSettings reads the session file. A missing or empty file means there is
// no session. Without processors, everything is recorded.
func readSettings(path string) (settings, error) {
	content, err := readOptional(path)
	if err != nil {
		return settings{}, err
	}
	s := settings{raw: string(content)}
	if len(content) == 0 {
		return s, nil
	}

	var sf sessionFile
	if err := yaml.Unmarshal(content, &sf); err != nil {
		return s, fmt.Errorf("the session file %s is not valid: %w", path, err)
	}
	if sf.Endpoint == "" {
		return s, fmt.Errorf("the session file %s has no endpoint", path)
	}
	s.endpoint = sf.Endpoint

	// Sorted by name, which is the order the tap applies them in: filter, then probabilistic_sampler.
	names := make([]string, 0, len(sf.Processors))
	for name := range sf.Processors {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		s.processors = append(s.processors, tap.Processor{Name: name, Config: sf.Processors[name]})
	}
	return s, nil
}

// readOptional returns the content of a file, or nothing when the file is
// missing or holds only white space.
func readOptional(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	return b, nil
}
