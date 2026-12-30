package summary

import (
	_ "embed"

	"github.com/baum-ai/baum/features"
)

// PublicVersion is the published prompt version.
const PublicVersion = "feature-summary-public-v1"

// RepositoryVersion requires semantic relevance for local highlights.
const RepositoryVersion = "feature-summary-repository-v1"

// RepositoryLinearVersion is RepositoryVersion for a feature with Linear
// context.
const RepositoryLinearVersion = "feature-summary-repository-v2"

var (
	//go:embed prompts/feature-summary-public-v1.txt
	publicFeaturePrompt string
	//go:embed prompts/pr-summary-public-v1.txt
	publicPullRequestPrompt string
)

// Public are the published prompt versions: one whose feature call reads
// the feature's current text.
var Public = Prompts{
	PublicVersion:     {Feature: publicFeaturePrompt, PullRequest: publicPullRequestPrompt, CurrentText: true},
	RepositoryVersion: {Feature: publicFeaturePrompt + repositoryNote, PullRequestVersion: PublicVersion, PullRequest: publicPullRequestPrompt, CurrentText: true},
	RepositoryLinearVersion: {Feature: publicFeaturePrompt + repositoryNote + linearNote, PullRequestVersion: PublicVersion, PullRequest: publicPullRequestPrompt,
		CurrentText: true},
}

const repositoryNote = `

# Local significance and relevance
Only decisions in key_eligible_decisions may be highlights. A highlight must explain a consequential product, architecture, behavior, interface or engineering tradeoff directly relevant to this feature. Preserve explicit human choices and their citations. Routine agent activity (running or publishing tests, lint/build checks, preparing a PR, bookkeeping, restating completion) is not a key decision. A testing/tooling policy that deliberately changes the repository may be significant; merely performing checks is not. Do not fill a quota. Return zero key decisions when none qualifies, even if decisions or pull requests exist. Do not substitute a decision from another outcome merely because it cites a shared file.`

// linearNote describes the Linear context a Linear version's input holds.
const linearNote = `

# Linear context
` + features.LinearNote + ` A pull request has "linear_issues", the keys of the issues it names; the input's "linear_issues" describe each of them once (its "key", "title", a short "description", its "state" and its "project"), and its "linear_projects" their projects (each with its "name", a short "description" and its "status"). Use issue and project titles and descriptions to say what the feature does and why, as far as its pull requests bear them out. Do not copy issue keys, project names or planning language into the text, and do not describe planned work that no pull request delivered.`
