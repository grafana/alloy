// Package postgresdsn parses postgres:// connection URLs without putting the
// URL, or the credentials in it, into the errors it returns.
package postgresdsn

import (
	"errors"
	"strings"

	"github.com/lib/pq"
)

// These errors are returned instead of the errors from net/url, which quote
// the connection string they were given, credentials included.
var (
	ErrInvalidScheme = errors.New("the DSN must start with postgres:// or postgresql://")
	ErrInvalidURL    = errors.New("the DSN is not a valid URL: percent-encode special characters such as '/', '?', '#' and '@' in the user name and password, and remove any whitespace or newlines around the DSN")
	ErrSpaceInValue  = errors.New("the DSN has a value with a space that postgres_exporter cannot parse, such as a space in the password")
)

// Parse returns the connection parameters of a postgres:// URL, keyed the way
// lib/pq names them.
func Parse(dsn string) (map[string]string, error) {
	scheme, _, _ := strings.Cut(dsn, "://")
	if !strings.EqualFold(scheme, "postgres") && !strings.EqualFold(scheme, "postgresql") {
		return nil, ErrInvalidScheme
	}

	raw, err := pq.ParseURL(dsn) //nolint:staticcheck // pq.ParseURL is deprecated but needed to extract DSN key-value pairs
	if err != nil {
		return nil, ErrInvalidURL
	}

	res := map[string]string{}
	if raw == "" {
		return res, nil
	}

	unescaper := strings.NewReplacer(`\'`, `'`, `\\`, `\`)

	// This split is the same one postgres_exporter does to fingerprint a DSN.
	// A space that leaves a piece without '=' makes it fail with an error
	// that quotes the whole connection string, password included, so such a
	// DSN is rejected here instead.
	for keypair := range strings.SplitSeq(raw, " ") {
		key, value, ok := strings.Cut(keypair, "=")
		if !ok {
			return nil, ErrSpaceInValue
		}

		// The text after a space inside a value can itself look like a
		// parameter. ParseURL quotes every value on both ends, so reject a
		// host, port or database name that is not, rather than let it replace
		// the real one.
		switch key {
		case "host", "port", "dbname":
			if len(value) < 2 || !strings.HasPrefix(value, "'") || !strings.HasSuffix(value, "'") {
				return nil, ErrSpaceInValue
			}
		}

		// Undo all the transformations ParseURL did: remove wrapping
		// quotes and then unescape the escaped characters.
		value = strings.TrimPrefix(value, "'")
		value = strings.TrimSuffix(value, "'")
		value = unescaper.Replace(value)

		res[key] = value
	}

	return res, nil
}
