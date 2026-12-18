package glob

import "log/slog"

// Globber provides file path globbing functionality.
// Platform-specific implementations control options like case sensitivity.
type Globber interface {
	// FilepathGlob returns a list of file paths matching the pattern.
	// A permission error can accompany partial results.
	FilepathGlob(pattern string) ([]string, error)
	// PathMatch returns true if the path matches the pattern.
	PathMatch(pattern, path string) (bool, error)
}

// PermissionWarnings records the first permission failure per glob pattern in a scan.
type PermissionWarnings map[string]string

// Report logs a permission failure if it differs from the previous scan.
func (w *PermissionWarnings) Report(logger *slog.Logger, previous PermissionWarnings, pattern string, err error) {
	if _, seen := (*w)[pattern]; seen {
		return
	}
	if *w == nil {
		*w = make(PermissionWarnings)
	}
	detail := err.Error()
	(*w)[pattern] = detail
	if previous[pattern] != detail {
		logger.Warn("permission denied while expanding file glob", "pattern", pattern, "err", err)
	}
}
