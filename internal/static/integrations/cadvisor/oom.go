package cadvisor

import (
	"bytes"
	"path"
	"regexp"
	"sync"

	info "github.com/google/cadvisor/lib/model"
)

var (
	// Patterns matching cAdvisor's utils/oomparser for pre-5.0 and 5.0+ Linux kernels.
	oomStartRegexp           = regexp.MustCompile(`invoked oom-killer:`)
	oomKillRegexp            = regexp.MustCompile(`oom-kill:constraint=(.*),nodemask=(.*),cpuset=(.*),mems_allowed=(.*),oom_memcg=(.*),task_memcg=(.*),task=(.*),pid=(.*),uid=(.*)`)
	oomLegacyContainerRegexp = regexp.MustCompile(`Task in (.*) killed as a result of limit of (.*)`)
	oomKilledProcessRegexp   = regexp.MustCompile(`Killed process ([0-9]+) \((.+)\)`)
)

// infoProvider matches the unexported interface accepted by metrics.NewPrometheusCollector.
type infoProvider interface {
	GetRequestedContainersInfo(containerName string, options info.RequestOptions) (map[string]*info.ContainerInfo, error)
	GetVersionInfo() (*info.VersionInfo, error)
	GetMachineInfo() (*info.MachineInfo, error)
}

// oomTracker stores cumulative per-container OOM-kill counts for one integration instance.
type oomTracker struct {
	mu          sync.Mutex
	byContainer map[string]uint64
}

func newOOMTracker() *oomTracker {
	return &oomTracker{
		byContainer: make(map[string]uint64),
	}
}

func (t *oomTracker) record(containerName string) {
	if containerName == "" {
		return
	}
	t.mu.Lock()
	t.byContainer[containerName]++
	t.mu.Unlock()
}

func (t *oomTracker) count(containerName string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byContainer[containerName]
}

// wrapForOOM overlays per-container OOM counts onto ContainerStats returned to
// metrics.NewPrometheusCollector. cAdvisor's lean lib/manager leaves OOMEvents at 0.
func wrapForOOM(p infoProvider, tracker *oomTracker) infoProvider {
	if tracker == nil {
		return p
	}
	return &oomInfoProvider{
		infoProvider: p,
		tracker:      tracker,
	}
}

type oomInfoProvider struct {
	infoProvider
	tracker *oomTracker
}

func (p *oomInfoProvider) GetRequestedContainersInfo(containerName string, options info.RequestOptions) (map[string]*info.ContainerInfo, error) {
	infos, err := p.infoProvider.GetRequestedContainersInfo(containerName, options)
	if len(infos) == 0 {
		return infos, err
	}

	p.tracker.mu.Lock()
	defer p.tracker.mu.Unlock()
	if len(p.tracker.byContainer) == 0 {
		return infos, err
	}

	out := make(map[string]*info.ContainerInfo, len(infos))
	for k, ci := range infos {
		if ci == nil {
			out[k] = nil
			continue
		}
		count := p.tracker.byContainer[ci.Name]
		if count == 0 || len(ci.Stats) == 0 {
			out[k] = ci
			continue
		}
		// Copy ContainerInfo and ContainerStats so we never mutate pointers owned
		// by cAdvisor's in-memory cache across concurrent scrapes.
		ciCopy := *ci
		ciCopy.Stats = make([]*info.ContainerStats, len(ci.Stats))
		for i, stats := range ci.Stats {
			if stats == nil {
				continue
			}
			sCopy := *stats
			sCopy.OOMEvents = count
			ciCopy.Stats[i] = &sCopy
		}
		out[k] = &ciCopy
	}
	return out, err
}

// oomParser tracks multi-line OOM kill records from /dev/kmsg message bodies.
type oomParser struct {
	inOOM         bool
	containerName string
}

func (p *oomParser) parseLine(line string) (string, bool) {
	if oomStartRegexp.MatchString(line) {
		p.inOOM = true
		p.containerName = "/"
		return "", false
	}
	if !p.inOOM {
		return "", false
	}
	if match := oomKillRegexp.FindStringSubmatch(line); match != nil {
		name := path.Join("/", match[6])
		p.inOOM = false
		p.containerName = ""
		return name, true
	}
	if match := oomLegacyContainerRegexp.FindStringSubmatch(line); match != nil {
		p.containerName = path.Join("/", match[1])
		return "", false
	}
	if oomKilledProcessRegexp.MatchString(line) {
		name := p.containerName
		p.inOOM = false
		p.containerName = ""
		return name, true
	}
	return "", false
}

// extractKmsgMessage returns the first line of the message body from a /dev/kmsg
// record formatted as "PRIORITY,SEQUENCE,TIMESTAMP,FLAGS[,CALLER];MESSAGE\n".
func extractKmsgMessage(raw []byte) (string, bool) {
	idx := bytes.IndexByte(raw, ';')
	if idx < 0 {
		return "", false
	}
	body := raw[idx+1:]
	if nl := bytes.IndexByte(body, '\n'); nl >= 0 {
		body = body[:nl]
	}
	if len(body) == 0 {
		return "", false
	}
	return string(body), true
}
