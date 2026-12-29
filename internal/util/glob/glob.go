package glob

import (
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Globber provides file path globbing functionality.
// Platform-specific implementations control options like case sensitivity.
type Globber interface {
	// FilepathGlob returns a list of file paths matching the pattern.
	FilepathGlob(pattern string) ([]string, error)
	// PathMatch returns true if the path matches the pattern.
	PathMatch(pattern, path string) (bool, error)
}

// pathMatchCaseInsensitive reports whether path matches pattern, ignoring case.
// doublestar.PathMatch has no case-insensitive option, so both sides are folded
// before matching. Globbers for case-insensitive file systems use it so that
// exclusions compare names the same way discovery does.
func pathMatchCaseInsensitive(pattern, path string) (bool, error) {
	return doublestar.PathMatch(strings.ToLower(pattern), strings.ToLower(path))
}
