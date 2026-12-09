package signedcommits

import (
	"strings"
	"testing"

	"github.com/google/go-github/v57/github"
	"github.com/stretchr/testify/require"
)

func commit(sha string, verified bool, reason string) *github.RepositoryCommit {
	return &github.RepositoryCommit{
		SHA: github.String(sha),
		Commit: &github.Commit{Verification: &github.SignatureVerification{
			Verified: github.Bool(verified),
			Reason:   github.String(reason),
		}},
	}
}

func TestUnsignedCommits(t *testing.T) {
	tests := []struct {
		name    string
		commits []*github.RepositoryCommit
		want    []string
	}{
		{"none", nil, nil},
		{"all signed", []*github.RepositoryCommit{commit("a", true, "valid")}, nil},
		{
			"mixed",
			[]*github.RepositoryCommit{commit("a", true, "valid"), commit("b", false, "unsigned"), commit("c", false, "no_user")},
			[]string{"b", "c"},
		},
		{"transient failure is ignored", []*github.RepositoryCommit{commit("a", false, "gpgverify_unavailable")}, nil},
		{"missing verification", []*github.RepositoryCommit{{SHA: github.String("a")}}, []string{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, unsignedCommits(tt.commits))
		})
	}
}

func TestBodies(t *testing.T) {
	body := unsignedBody("octocat", []string{"0123456789abcdef", "abc"})
	require.True(t, strings.HasPrefix(body, Marker))
	require.Contains(t, body, "@octocat")
	require.Contains(t, body, "- `0123456789`\n")
	require.Contains(t, body, "- `abc`\n")

	require.True(t, strings.HasPrefix(signedBody(), Marker))
}
