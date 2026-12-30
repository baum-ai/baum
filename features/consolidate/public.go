package consolidate

import (
	_ "embed"

	linear "github.com/baum-ai/baum/features"
)

// PublicVersion is the published prompt version.
const PublicVersion = "feature-consolidate-public-v1"

// RepositoryVersion permits repair of a small semantically mixed local group.
const RepositoryVersion = "feature-consolidate-repository-v1"

// RepositoryLinearVersion is RepositoryVersion for a call with Linear
// context.
const RepositoryLinearVersion = "feature-consolidate-repository-v2"

var (
	//go:embed prompts/feature-merge-public-v1.txt
	publicMergePrompt string
	//go:embed prompts/feature-split-repository-v1.txt
	repositorySplitPrompt string
	//go:embed prompts/feature-split-public-v1.txt
	publicSplitPrompt string
)

// Public are the published prompt versions: one whose merge call sees each
// feature's digest and its pull requests' summaries.
var Public = Prompts{
	PublicVersion:           {Merge: publicMergePrompt, Split: publicSplitPrompt, Contextual: true},
	RepositoryVersion:       {Merge: publicMergePrompt, Split: repositorySplitPrompt, Contextual: true},
	RepositoryLinearVersion: {Merge: publicMergePrompt + mergeLinearNote, Split: repositorySplitPrompt + splitLinearNote, Contextual: true},
}

// mergeLinearNote and splitLinearNote describe the Linear context a Linear
// version's input holds.
const (
	mergeLinearNote = `

# Linear context
` + linear.LinearNote + ` A feature has "linear_issues" (the keys of issues its pull requests name) and "linear_projects" (the projects of those issues). Features naming the same issue or in the same project are worth comparing; merge them only when the combined work has one purpose. A shared broad issue or project is no evidence for a merge.`
	splitLinearNote = `

# Linear context
` + linear.LinearNote + ` A pull request has "linear_issues" (each with its "key", "title", "state" and "project"). Pull requests naming the same issue usually belong in the same part when their outcome matches. Different projects suggest different outcomes: a feature whose pull requests fall into unrelated projects is evidence of separate outcomes to split; one project alone is no reason to keep together work with separate purposes.`
)
