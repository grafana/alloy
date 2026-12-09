package signedcommits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/google/go-github/v57/github"
	"github.com/spf13/cobra"

	"github.com/grafana/alloy/tools/internal/prcomment"
)

const (
	// Marker identifies the comment posted by this command.
	Marker = "<!-- signed-commits-check -->"
	// Label is set on pull requests that have unsigned commits.
	Label = "needs-signed-commits"

	contributingURL = "https://github.com/grafana/alloy/blob/main/docs/developer/contributing.md#signed-commits"
)

// transientReasons are GitHub verification failures that say nothing about the
// commit itself, so they must not make us nag the author.
var transientReasons = map[string]bool{
	"gpgverify_unavailable": true,
	"gpgverify_error":       true,
}

func checkCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Comment on and label the pull request of the current GitHub Actions run if it has unsigned commits",
		Long: `Posts a comment tagging the pull request author when commits are not signed.
When a later run finds all commits signed, the comment is updated to say so
and the label is removed. Nothing is posted for pull requests that were
always signed.

Reads GITHUB_TOKEN and the run context from the GitHub Actions environment.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return check(cmd.Context())
		},
	}
}

func check(ctx context.Context) error {
	var event struct {
		PullRequest struct {
			Number  int
			Commits int
			User    struct{ Login string }
		} `json:"pull_request"`
	}
	data, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH"))
	if err != nil {
		return fmt.Errorf("reading the GitHub event: %w", err)
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return err
	}
	pr := event.PullRequest.Number
	owner, repo, ok := strings.Cut(os.Getenv("GITHUB_REPOSITORY"), "/")
	if pr == 0 || !ok {
		return errors.New("not running for a pull request in GitHub Actions")
	}

	client := github.NewClient(nil).WithAuthToken(os.Getenv("GITHUB_TOKEN"))

	var commits []*github.RepositoryCommit
	opts := &github.ListOptions{PerPage: 100}
	for {
		page, resp, err := client.PullRequests.ListCommits(ctx, owner, repo, pr, opts)
		if err != nil {
			return fmt.Errorf("listing commits: %w", err)
		}
		commits = append(commits, page...)
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	unsigned := unsignedCommits(commits)
	// DEMO ONLY: pretend the last commit is unsigned. Remove before merging.
	if os.Getenv("DEMO_UNSIGNED") != "" && len(commits) > 0 {
		unsigned = append(unsigned, commits[len(commits)-1].GetSHA())
	}
	if len(unsigned) == 0 {
		// The API lists at most 250 commits. Don't claim everything is signed
		// when some commits could not be checked.
		if len(commits) < event.PullRequest.Commits {
			return fmt.Errorf("checked only %d of %d commits: the API lists at most 250", len(commits), event.PullRequest.Commits)
		}
		return markSigned(ctx, client, owner, repo, pr)
	}

	body := unsignedBody(event.PullRequest.User.Login, unsigned)
	if err := prcomment.Upsert(ctx, client, owner, repo, pr, Marker, body); err != nil {
		return err
	}
	if _, _, err := client.Issues.AddLabelsToIssue(ctx, owner, repo, pr, []string{Label}); err != nil {
		return fmt.Errorf("adding the %s label: %w", Label, err)
	}
	return nil
}

// markSigned updates a previous reminder, if any, and removes the label.
func markSigned(ctx context.Context, client *github.Client, owner, repo string, pr int) error {
	if _, err := prcomment.UpdateExisting(ctx, client, owner, repo, pr, Marker, signedBody()); err != nil {
		return err
	}
	resp, err := client.Issues.RemoveLabelForIssue(ctx, owner, repo, pr, Label)
	if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		return fmt.Errorf("removing the %s label: %w", Label, err)
	}
	return nil
}

// unsignedCommits returns the SHAs of the commits without a verified signature.
func unsignedCommits(commits []*github.RepositoryCommit) []string {
	var shas []string
	for _, c := range commits {
		v := c.GetCommit().GetVerification()
		if v.GetVerified() || transientReasons[v.GetReason()] {
			continue
		}
		shas = append(shas, c.GetSHA())
	}
	return shas
}

func unsignedBody(author string, shas []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n### ⚠️ Unsigned commits\n\n", Marker)
	fmt.Fprintf(&b, "@%s, this pull request has commits without a verified signature. "+
		"Grafana Labs repositories require signed commits, so it can't be merged until they are signed.\n\n", author)
	for _, sha := range shas {
		fmt.Fprintf(&b, "- `%s`\n", sha[:min(len(sha), 10)])
	}
	fmt.Fprintf(&b, "\nSee [Signed commits](%s).\n", contributingURL)
	return b.String()
}

func signedBody() string {
	return Marker + "\n### ✅ All commits are signed\n\nThe unsigned commits reported earlier are fixed.\n"
}
