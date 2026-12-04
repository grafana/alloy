package tapextension

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/grafana/alloy/extension/tap/internal/tap"
)

// settings is what the session file says.
type settings struct {
	// active is false when there is no session: the tap is off.
	active bool
	// destination is where to send. Only set when active.
	destination tap.Destination
	processors  []tap.Processor
	// raw is the file's content, to tell whether anything changed.
	raw string
}

// sessionFile is the content of the session file. The file only says which of
// the extension's destinations to use, and what to record. It can't say where
// to send: the destinations are in the collector's configuration, so changing
// where the traces go needs the same permissions as changing that configuration.
type sessionFile struct {
	// Sessions is a list so that one day more than one session can run. Today
	// at most one is allowed. An empty or missing list means there is no session.
	Sessions []sessionEntry `yaml:"sessions"`
}

type sessionEntry struct {
	// Destination is the name of one of the extension's destinations.
	Destination string `yaml:"destination"`
	// Processors are the settings of collector processors, by name.
	Processors map[string]map[string]any `yaml:"processors"`
}

// readSettings reads the session file. A missing or empty file means there is
// no session. Without processors, everything is recorded.
func readSettings(path string, destinations map[string]tap.Destination) (settings, error) {
	content, err := readOptional(path)
	if err != nil {
		return settings{}, err
	}
	s := settings{raw: string(content)}
	if len(content) == 0 {
		return s, nil
	}

	var sf sessionFile
	if err := decodeStrict(content, &sf); err != nil {
		return s, fmt.Errorf("the session file %s is not valid: %w", path, err)
	}
	if len(sf.Sessions) == 0 {
		return s, nil
	}
	if len(sf.Sessions) > 1 {
		return s, fmt.Errorf("the session file %s has %d sessions: only one session at a time is supported", path, len(sf.Sessions))
	}
	entry := sf.Sessions[0]
	if entry.Destination == "" {
		return s, fmt.Errorf("the session file %s has a session without a destination, use one of: %v", path, destinationNames(destinations))
	}
	destination, ok := destinations[entry.Destination]
	if !ok {
		return s, fmt.Errorf("the session file %s names the destination %q, which is not one of the extension's destinations: %v", path, entry.Destination, destinationNames(destinations))
	}
	s.active = true
	s.destination = destination

	// Sorted by name, which is the order the tap applies them in: filter, then probabilistic_sampler.
	names := make([]string, 0, len(entry.Processors))
	for name := range entry.Processors {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		s.processors = append(s.processors, tap.Processor{Name: name, Config: entry.Processors[name]})
	}
	return s, nil
}

// decodeStrict decodes YAML and rejects keys it doesn't know. A file in the
// format of an earlier version, with an `endpoint`, fails with a message that
// says what changed, instead of being ignored.
func decodeStrict(content []byte, out *sessionFile) error {
	var top map[string]any
	if err := yaml.Unmarshal(content, &top); err != nil {
		return err
	}
	if _, ok := top["endpoint"]; ok {
		return errors.New("`endpoint` is not allowed: where to send is set in the `destinations` of the tap extension in the collector's configuration, and the file names one with `sessions[].destination`")
	}
	dec := yaml.NewDecoder(bytes.NewReader(content))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func destinationNames(destinations map[string]tap.Destination) []string {
	names := make([]string, 0, len(destinations))
	for name := range destinations {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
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
