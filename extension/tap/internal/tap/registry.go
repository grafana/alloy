package tap

import (
	"slices"
	"sync"
)

var (
	tapsMu sync.Mutex
	taps   []string
)

// RegisterTap records that a tap processor is running, so that a client can
// tell which pipelines are tapped. It returns a function that removes it.
func RegisterTap(id string) func() {
	tapsMu.Lock()
	defer tapsMu.Unlock()
	taps = append(taps, id)
	return func() {
		tapsMu.Lock()
		defer tapsMu.Unlock()
		if i := slices.Index(taps, id); i >= 0 {
			taps = slices.Delete(taps, i, i+1)
		}
	}
}

// Taps lists the pipelines that have a tap in this process.
func Taps() []string {
	tapsMu.Lock()
	defer tapsMu.Unlock()
	names := slices.Clone(taps)
	slices.Sort(names)
	return names
}
