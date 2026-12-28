package postgresdsn

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name     string
		dsn      string
		expected map[string]string
	}{
		{
			name: "all parts",
			dsn:  "postgres://app:s3cret@db.example.com:5432/orders?sslmode=require",
			expected: map[string]string{
				"user":     "app",
				"password": "s3cret",
				"host":     "db.example.com",
				"port":     "5432",
				"dbname":   "orders",
				"sslmode":  "require",
			},
		},
		{
			name:     "empty URL",
			dsn:      "postgresql://",
			expected: map[string]string{},
		},
		{
			// The options value is split the same way postgres_exporter
			// splits it, which is harmless because only the host, port and
			// database name are read.
			name: "options with an encoded space",
			dsn:  "postgres://app:s3cret@db.example.com/orders?options=-c%20statement_timeout%3D5000",
			expected: map[string]string{
				"user":              "app",
				"password":          "s3cret",
				"host":              "db.example.com",
				"dbname":            "orders",
				"options":           "-c",
				"statement_timeout": "5000",
			},
		},
		{
			name: "encoded @ in the database name",
			dsn:  "postgres://app:s3cret@db.example.com/my%40orders",
			expected: map[string]string{
				"user":     "app",
				"password": "s3cret",
				"host":     "db.example.com",
				"dbname":   "my@orders",
			},
		},
		{
			name: "Azure user name in the query",
			dsn:  "postgres://db.example.com:5432/orders?user=admin@myserver&password=s3cret",
			expected: map[string]string{
				"user":     "admin@myserver",
				"password": "s3cret",
				"host":     "db.example.com",
				"port":     "5432",
				"dbname":   "orders",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := Parse(tc.dsn)
			require.NoError(t, err)
			require.Equal(t, tc.expected, actual)
		})
	}
}

func TestParse_Errors(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		err  error
		// secrets are the password and the fragments of it that the URL
		// parser or lib/pq would quote in their own errors.
		secrets []string
	}{
		{
			name:    "unsupported scheme",
			dsn:     "mysql://app:s3cret@db.example.com/orders",
			err:     ErrInvalidScheme,
			secrets: []string{"s3cret"},
		},
		{
			name:    "key-value connection string",
			dsn:     "host=db.example.com password=s3cret",
			err:     ErrInvalidScheme,
			secrets: []string{"s3cret"},
		},
		{
			name:    "trailing newline",
			dsn:     "postgres://app:s3cret@db.example.com/orders\n",
			err:     ErrInvalidURL,
			secrets: []string{"s3cret"},
		},
		{
			name:    "invalid percent-escape in the password",
			dsn:     "postgres://app:s3cr%t@db.example.com:5432/orders",
			err:     ErrInvalidURL,
			secrets: []string{"s3cr%t", "%t"},
		},
		{
			// The URL parser reads ":s3" as an invalid port, which it quotes
			// together with the whole DSN.
			name:    "unescaped slash in the password",
			dsn:     "postgres://app:s3/cr3t@db.example.com/orders",
			err:     ErrInvalidURL,
			secrets: []string{"s3/cr3t", ":s3", "cr3t"},
		},
		{
			name:    "encoded space in the password",
			dsn:     "postgres://app:s3%20cr3t@db.example.com/orders",
			err:     ErrSpaceInValue,
			secrets: []string{"s3 cr3t", "s3%20cr3t", "cr3t"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.dsn)
			require.ErrorIs(t, err, tc.err)
			require.NotContains(t, err.Error(), tc.dsn)
			for _, secret := range tc.secrets {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

// TestParse_SchemeWithoutSeparator covers a bare scheme, which has no "://"
// and so is not a URL at all. It must be refused as a wrong scheme rather
// than falling through to the URL parser and coming back as a malformed URL.
func TestParse_SchemeWithoutSeparator(t *testing.T) {
	for _, dsn := range []string{"postgres", "postgresql", "POSTGRES"} {
		t.Run(dsn, func(t *testing.T) {
			_, err := Parse(dsn)
			require.ErrorIs(t, err, ErrInvalidScheme)
		})
	}
}
