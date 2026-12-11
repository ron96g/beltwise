package main

import (
	"net/http"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// newConnectorRegistry registers a connector for every source type the factory supports (ADR-0104). It is a function,
// not inline wiring, so a test can prove every authored Source type has a fetcher (a missing registration is otherwise
// only visible as a failing sync at runtime).
func newConnectorRegistry(githubAPI, gitlabAPI string, tokens *credential.Registry) *source.Registry {
	connectors := source.NewRegistry()
	github := &source.GitHub{BaseURL: githubAPI, Tokens: tokens, Identities: tokens}
	connectors.Register("github", github, github)
	connectors.RegisterPullRequests("github", github)
	// A later publish rewrites the pull request's description (ADR-0166).
	connectors.RegisterPullRequestUpdates("github", github)
	connectors.RegisterIssues("github", github)
	connectors.RegisterReviews("github", github)
	// `github-pr` (ADR-0094): open pull requests pinned at their head; comments and reviews write back to the same PR.
	githubPRs := source.GitHubPullRequests{GitHub: github}
	connectors.Register("github-pr", githubPRs, githubPRs)
	connectors.RegisterReviews("github-pr", githubPRs)
	// The pull request's discussion and CI for a review run's pr-context input (ADR-0158).
	connectors.RegisterPullRequestContext("github-pr", githubPRs)
	// The pull request an item opened is watched for feedback and answered in its threads (ADR-0161); an issue source
	// opens its pull requests in the same repository, so both types read and reply through the pulls API.
	for _, t := range []string{"github", "github-pr"} {
		connectors.RegisterPullRequestStatus(t, githubPRs)
		connectors.RegisterReviewReplies(t, githubPRs)
	}
	connectors.RegisterPullRequestContext("github", githubPRs)
	// A reviewed pull request's follow-up rounds (ADR-0172): reactions on the factory's threads and the review delta.
	connectors.RegisterThreadAcknowledger("github-pr", githubPRs)
	connectors.RegisterRevisionComparer("github-pr", githubPRs)

	// GitLab (ADR-0163 F2). `gitlab` reads issues and writes back notes; it registers no merge request publisher, since
	// GitLab numbers issues and merge requests separately: an issue item's merge request opens through the `gitlab-mr`
	// repository host. `gitlab-mr` serves every merge-request capability.
	gl := &source.GitLab{BaseURL: gitlabAPI, Tokens: tokens}
	glIssues := source.GitLabIssues{GitLab: gl}
	connectors.Register("gitlab", glIssues, glIssues)
	connectors.RegisterIssues("gitlab", glIssues)
	connectors.RegisterReplies("gitlab", glIssues)
	glMRs := source.GitLabMergeRequests{GitLab: gl}
	connectors.Register("gitlab-mr", glMRs, glMRs)
	connectors.RegisterPullRequests("gitlab-mr", glMRs)
	connectors.RegisterPullRequestUpdates("gitlab-mr", glMRs)
	connectors.RegisterReviews("gitlab-mr", glMRs)
	connectors.RegisterPullRequestContext("gitlab-mr", glMRs)
	connectors.RegisterPullRequestStatus("gitlab-mr", glMRs)
	connectors.RegisterReviewReplies("gitlab-mr", glMRs)
	connectors.RegisterThreadAcknowledger("gitlab-mr", glMRs)
	connectors.RegisterRevisionComparer("gitlab-mr", glMRs)
	// An item's base (ADR-0168) resolves through its repository's host type: `github` and `gitlab-mr`.
	connectors.RegisterBaseResolver("github", githubPRs)
	connectors.RegisterBaseLog("github", githubPRs)
	connectors.RegisterBaseResolver("gitlab-mr", glMRs)
	connectors.RegisterBaseLog("gitlab-mr", glMRs)
	// The types whose items are change requests, so a follow-up can be created from them (ADR-0221).
	connectors.RegisterChangeRequestSource("github-pr")
	connectors.RegisterChangeRequestSource("gitlab-mr")
	return connectors
}

// newForgeTokens registers a credential provider for every forge credential type (ADR-0222).
func newForgeTokens(githubAPI string, secrets secret.Resolver) *credential.Registry {
	tokens := credential.NewRegistry()
	tokens.Register(credential.TypeStatic, credential.Static{Secrets: secrets})
	tokens.Register(credential.TypeGitHubApp, &credential.GitHubApp{Secrets: secrets, BaseURL: githubAPI,
		Client: &http.Client{Timeout: 30 * time.Second}})
	return tokens
}
