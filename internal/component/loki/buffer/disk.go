package buffer

import (
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/disk"

	"github.com/grafana/alloy/internal/component"
)

const (
	// diskReserveSegments is how many segments of free space loki.buffer
	// keeps on the disk. With less, it removes its own oldest buffered
	// entries to make room for new ones.
	diskReserveSegments = 2

	// unhealthyFor is how long a failed disk operation keeps the component
	// unhealthy.
	unhealthyFor = time.Minute
)

// diskFreeFunc returns the free bytes of the filesystem that holds path.
type diskFreeFunc func(path string) (uint64, error)

func freeBytes(path string) (uint64, error) {
	u, err := disk.Usage(path)
	if err != nil {
		return 0, err
	}
	return u.Free, nil
}

// makeRoom removes the oldest closed segments of victims, oldest first
// across all of them, until the filesystem that holds dir has
// diskReserveSegments segments of segmentSize free. When the disk is nearly
// full, this keeps the newest buffered entries, which are the ones a replay
// needs, instead of failing to write them.
func (c *Component) makeRoom(dir string, segmentSize int, victims []*partition) {
	if c.diskFree == nil {
		return
	}
	need := uint64(diskReserveSegments * segmentSize)

	for {
		free, err := c.diskFree(dir)
		if err != nil || free >= need {
			// When free space can't be read, the write itself shows whether
			// there is room.
			return
		}

		var oldest *partition
		var oldestSeg segmentInfo
		for _, p := range victims {
			s, ok := p.oldestClosed()
			if ok && (oldest == nil || s.mtime.Before(oldestSeg.mtime)) {
				oldest, oldestSeg = p, s
			}
		}
		if oldest == nil {
			return
		}

		if err := oldest.dropThrough(oldestSeg.index); err != nil {
			c.noteDiskError(err)
			c.warns.warn(c.opts.Logger, "disk-low-error:"+oldest.name, "failed to remove old entries to make room on the disk", "partition", oldest.name, "err", err)
			return
		}
		c.warns.warn(c.opts.Logger, "disk-low:"+oldest.name, "the disk is almost full, removing the oldest buffered entries of a partition to make room",
			"partition", oldest.name, "free_bytes", free)
	}
}

// partitionList returns the partitions of the current config.
func (c *Component) partitionList() []*partition {
	v := c.view.Load()
	if v == nil {
		return nil
	}
	out := make([]*partition, 0, len(v.partitions))
	for _, p := range v.partitions {
		out = append(out, p)
	}
	return out
}

// diskHealth remembers the last failed disk operation.
type diskHealth struct {
	mu  sync.Mutex
	err error
	at  time.Time
}

// noteDiskError makes the component unhealthy for unhealthyFor.
func (c *Component) noteDiskError(err error) {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()
	c.health.err = err
	c.health.at = time.Now()
}

// CurrentHealth implements component.HealthComponent. loki.buffer is
// unhealthy for a minute after an operation on its data directory fails.
func (c *Component) CurrentHealth() component.Health {
	c.health.mu.Lock()
	defer c.health.mu.Unlock()

	if c.health.err != nil && time.Since(c.health.at) < unhealthyFor {
		return component.Health{
			Health:     component.HealthTypeUnhealthy,
			Message:    "a disk operation failed: " + c.health.err.Error(),
			UpdateTime: c.health.at,
		}
	}
	return component.Health{
		Health:     component.HealthTypeHealthy,
		Message:    "buffering",
		UpdateTime: time.Now(),
	}
}
