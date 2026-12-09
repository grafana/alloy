package tap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/open-telemetry/opentelemetry-collector-contrib/extension/storage/filestorage"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/extension"
)

// queueBytes bounds a persistent queue on disk.
const queueBytes = 256 << 20

// queueStorage is the stock file_storage extension, created for one session,
// which holds the persistent sending queue of the session's traces exporter.
// Each session has a directory named after the session key, so the same
// settings find the same queue after a restart, and other settings never
// replay it.
type queueStorage struct {
	ext extension.Extension
	id  component.ID
	dir string
}

func startQueueStorage(ctx context.Context, base, key string) (*queueStorage, error) {
	dir := filepath.Join(base, key)
	f := filestorage.NewFactory()
	cfg := f.CreateDefaultConfig().(*filestorage.Config)
	cfg.Directory = dir
	cfg.CreateDirectory = true
	// Validate also parses the permissions of the directory.
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("queue storage: %w", err)
	}
	id := component.NewIDWithName(f.Type(), "tap")
	ext, err := f.Create(ctx, extension.Settings{
		ID:                id,
		TelemetrySettings: componenttest.NewNopTelemetrySettings(),
		BuildInfo:         component.NewDefaultBuildInfo(),
	}, cfg)
	if err != nil {
		return nil, fmt.Errorf("queue storage: %w", err)
	}
	if err := ext.Start(ctx, componenttest.NewNopHost()); err != nil {
		return nil, fmt.Errorf("queue storage in %s: %w", dir, err)
	}
	return &queueStorage{ext: ext, id: id, dir: dir}, nil
}

// host is what the exporter finds its storage extension in.
func (q *queueStorage) host() component.Host {
	return storageHost{Host: componenttest.NewNopHost(), q: q}
}

type storageHost struct {
	component.Host
	q *queueStorage
}

func (h storageHost) GetExtensions() map[component.ID]component.Component {
	return map[component.ID]component.Component{h.q.id: h.q.ext}
}

// close closes the storage, and deletes the queue when remove is set.
func (q *queueStorage) close(remove bool) {
	_ = q.ext.Shutdown(context.Background())
	if remove {
		_ = os.RemoveAll(q.dir)
	}
}

// removeOtherQueues deletes the queues of sessions that are not keep, such as
// those a restarted collector never heard from again.
func removeOtherQueues(base, keep string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != keep {
			_ = os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}
