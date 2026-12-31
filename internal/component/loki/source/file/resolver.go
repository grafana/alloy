package file

import (
	"errors"
	"io/fs"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/util/glob"
)

type resolvedTarget struct {
	Path   string
	Labels model.LabelSet
}

// resolver converts discovery targets into concrete file paths to be tailed.
//
// Implementations may expand patterns (e.g., globs) and may yield multiple
// concrete files for a single input target. Glob resolution can yield readable
// paths while reporting permission failures encountered during traversal.
type resolver interface {
	Resolve(targets []discovery.Target) iter.Seq[resolvedTarget]
}

var _ resolver = (*staticResolver)(nil)

func newStaticResolver() *staticResolver {
	return &staticResolver{}
}

// staticResolver treats each discovery target as a concrete file reference.
// It does not perform any pattern expansion; the value of __path__ is returned
// as-is, paired with the target's non-reserved labels. Use when FileMatch is
// disabled and targets already point to specific files.
type staticResolver struct{}

func (s *staticResolver) Resolve(targets []discovery.Target) iter.Seq[resolvedTarget] {
	return func(yield func(resolvedTarget) bool) {
		for _, target := range targets {
			path, _ := target.Get(labelPath)
			labels := target.NonReservedLabelSet()
			if !yield(resolvedTarget{Path: path, Labels: labels}) {
				return
			}
		}
	}
}

var _ resolver = (*globResolver)(nil)

func newGlobResolver(logger *slog.Logger, ignoreOlderThan time.Duration) *globResolver {
	return newGlobResolverWithGlobber(logger, glob.NewGlobber(), ignoreOlderThan)
}

func newGlobResolverWithGlobber(logger *slog.Logger, globber glob.Globber, ignoreOlderThan time.Duration) *globResolver {
	return &globResolver{logger: logger, globber: globber, ignoreOlderThan: ignoreOlderThan}
}

// globResolver expands discovery targets using doublestar globbing. It reads
// __path__ as a glob pattern and yields one ResolvedTarget per matched file.
// If __path_exclude__ is present, matches that satisfy the exclude pattern are
// filtered out. Returned paths are normalized to absolute form. When
// ignoreOlderThan is non-zero, files older than that duration are skipped.
type globResolver struct {
	logger             *slog.Logger
	globber            glob.Globber
	ignoreOlderThan    time.Duration
	permissionWarnings glob.PermissionWarnings
}

func (s *globResolver) Resolve(targets []discovery.Target) iter.Seq[resolvedTarget] {
	return func(yield func(resolvedTarget) bool) {
		previousWarnings := s.permissionWarnings
		s.permissionWarnings = nil
		for _, target := range targets {
			targetPath, _ := target.Get(labelPath)
			labels := target.NonReservedLabelSet()

			matches, err := s.globber.FilepathGlob(targetPath)
			if errors.Is(err, fs.ErrPermission) {
				s.permissionWarnings.Report(s.logger, previousWarnings, targetPath, err)
			} else if err != nil {
				s.logger.Error("failed to resolve target", "error", err)
				continue
			}

			exclude, _ := target.Get(labelPathExclude)

			for _, m := range matches {
				if exclude != "" {
					if match, _ := s.globber.PathMatch(filepath.FromSlash(exclude), m); match {
						continue
					}
				}

				path, err := filepath.Abs(m)
				if err != nil {
					s.logger.Error("failed to resolve target", "error", err)
					continue
				}

				if s.ignoreOlderThan != 0 {
					fi, err := os.Stat(path)
					if err != nil {
						s.logger.Debug("failed to stat file, skipping", "path", path, "err", err)
						continue
					}
					if fi.IsDir() {
						continue
					}
					if fi.ModTime().Before(time.Now().Add(-s.ignoreOlderThan)) {
						continue
					}
				}

				if !yield(resolvedTarget{Path: path, Labels: labels}) {
					return
				}
			}
		}
	}
}
