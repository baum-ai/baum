package githubreads

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/prupdate"
)

// Bounds on an issue shown in the app, in bytes.
const (
	maxMentions   = 12
	maxIssueBody  = 64 << 10
	maxIssueReply = 16 << 10
)

// LinkedIssue is one issue linked to a pull request, as the app's list shows
// it. Linear issues fill StateType; GitHub issues fill Repository, Number and
// Closes.
type LinkedIssue struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Key         string `json:"key"`
	Title       string `json:"title"`
	State       string `json:"state"`
	StateReason string `json:"state_reason,omitempty"`
	StateType   string `json:"state_type,omitempty"`
	URL         string `json:"url"`
	Repository  string `json:"repository,omitempty"`
	Number      int    `json:"number,omitempty"`
	// Closes: GitHub links the issue to the pull request itself (a closing
	// keyword or the sidebar), rather than the description only mentioning it.
	Closes bool `json:"closes,omitempty"`
}

// LinkedIssues are a pull request's GitHub issues in list order (closing
// references, then description mentions) and the description they were found
// in, for other trackers to read their own references from.
type LinkedIssues struct {
	Issues []LinkedIssue
	Body   string
}

// IssueMarkdown is an issue with its text kept as the Markdown people wrote,
// bounded in size.
type IssueMarkdown struct {
	Repository    string
	Number        int
	Title         string
	State         string
	StateReason   string
	URL           string
	Author        string
	CreatedAt     string
	Body          string
	Labels        []string
	CommentsTotal int
	Comments      []IssueComment
}

// LinkedIssues reads the pull request's closing issue references and the
// issues its description mentions, in two requests at most. A mention that is
// a pull request or unknown to GitHub is dropped.
func (s *Service) LinkedIssues(ctx context.Context, repo github.Repository, number int) (LinkedIssues, error) {
	return cached(ctx, s, repo, number, "linked", func() (LinkedIssues, error) {
		read, err := s.Client.ReadPullRequestIssues(ctx, repo, number)
		if err != nil {
			return LinkedIssues{}, err
		}
		out := LinkedIssues{Issues: []LinkedIssue{}, Body: read.Body}
		seen := map[string]bool{}
		add := func(i github.IssueSummary, closes bool) {
			id := "github:" + i.Repository + "#" + strconv.Itoa(i.Number)
			if seen[strings.ToLower(id)] {
				return
			}
			seen[strings.ToLower(id)] = true
			key := "#" + strconv.Itoa(i.Number)
			if !strings.EqualFold(i.Repository, repo.Owner+"/"+repo.Name) {
				key = i.Repository + key
			}
			out.Issues = append(out.Issues, LinkedIssue{ID: id, Provider: "github", Key: key, Title: bounded(i.Title, maxExcerpt), State: strings.ToLower(i.State),
				StateReason: strings.ToLower(i.StateReason), URL: i.URL, Repository: i.Repository, Number: i.Number, Closes: closes})
		}
		for _, i := range read.Closing {
			add(i, true)
		}
		var refs []github.IssueRef
		for _, ref := range mentions(read.Body, repo) {
			if !seen[strings.ToLower("github:"+ref.Owner+"/"+ref.Name+"#"+strconv.Itoa(ref.Number))] {
				refs = append(refs, ref)
			}
		}
		found, err := s.Client.ReadIssueSummaries(ctx, repo, refs)
		if err != nil {
			return LinkedIssues{}, err
		}
		for _, i := range found {
			add(i, false)
		}
		return out, nil
	})
}

// IssueMarkdown reads one issue, sharing Issue's cache entries, with its
// body and comments as Markdown. A number that is a pull request fails as
// not found.
func (s *Service) IssueMarkdown(ctx context.Context, repo github.Repository, number int) (IssueMarkdown, error) {
	read, err := cached(ctx, s, repo, number, "issue", func() (github.Issue, error) {
		return s.Client.ReadIssue(ctx, repo, number)
	})
	if err != nil {
		var refusal *prupdate.Error
		if errors.As(err, &refusal) && refusal.Code == prupdate.NotFound {
			return IssueMarkdown{}, &prupdate.Error{Code: prupdate.NotFound, Message: "GitHub has no issue with this number in the repository. It may be a pull request."}
		}
		return IssueMarkdown{}, err
	}
	out := IssueMarkdown{Repository: read.Repository, Number: read.Number, Title: bounded(read.Title, maxExcerpt), State: strings.ToLower(read.State),
		StateReason: strings.ToLower(read.StateReason), URL: read.URL, Author: read.Author, CreatedAt: read.CreatedAt.UTC().Format(time.RFC3339),
		Body: boundedBytes(read.Body, maxIssueBody), Labels: []string{}, CommentsTotal: max(read.CommentsTotal, len(read.Comments)), Comments: []IssueComment{}}
	out.Labels = append(out.Labels, read.Labels...)
	for _, c := range read.Comments {
		out.Comments = append(out.Comments, IssueComment{Author: c.Author, Body: boundedBytes(c.Body, maxIssueReply), CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339), URL: c.URL})
	}
	return out, nil
}

var (
	mentionURL  = regexp.MustCompile(`https://([A-Za-z0-9.-]+)/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9_.-]+)/issues/([0-9]{1,9})\b`)
	mentionFull = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/.#&-])([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9_.-]+)#([0-9]{1,9})\b`)
	mentionBare = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/#&-])#([0-9]{1,9})\b`)
)

// mentions lists the issues a pull request description refers to, in order
// of appearance, at most maxMentions distinct: issue URLs on repo's host, owner/name#n
// and bare #n (in repo). Code blocks and code spans are ignored. Some may be
// pull requests; GitHub tells.
func mentions(body string, repo github.Repository) []github.IssueRef {
	text := withoutCode(body)
	type found struct {
		at  int
		ref github.IssueRef
	}
	var all []found
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	for _, m := range mentionURL.FindAllStringSubmatchIndex(text, -1) {
		// Only issue URLs on the pull request's host, github.com or its
		// Enterprise server.
		if !strings.EqualFold(text[m[2]:m[3]], repo.Host) {
			continue
		}
		all = append(all, found{m[0], github.IssueRef{Owner: text[m[4]:m[5]], Name: strings.TrimSuffix(text[m[6]:m[7]], ".git"), Number: number(text[m[8]:m[9]])}})
	}
	for _, m := range mentionFull.FindAllStringSubmatchIndex(text, -1) {
		all = append(all, found{m[2], github.IssueRef{Owner: text[m[2]:m[3]], Name: text[m[4]:m[5]], Number: number(text[m[6]:m[7]])}})
	}
	for _, m := range mentionBare.FindAllStringSubmatchIndex(text, -1) {
		all = append(all, found{m[2], github.IssueRef{Owner: repo.Owner, Name: repo.Name, Number: number(text[m[2]:m[3]])}})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at < all[j].at })
	var out []github.IssueRef
	seen := map[string]bool{}
	for _, f := range all {
		key := strings.ToLower(f.ref.Owner + "/" + f.ref.Name + "#" + strconv.Itoa(f.ref.Number))
		if f.ref.Number < 1 || seen[key] {
			continue
		}
		if len(out) == maxMentions {
			break
		}
		seen[key] = true
		out = append(out, f.ref)
	}
	return out
}

// withoutCode blanks the fenced code blocks and inline code spans of
// Markdown, keeping every other character where it is.
func withoutCode(body string) string {
	var out strings.Builder
	fence := ""
	for _, line := range strings.SplitAfter(body, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(strings.TrimSpace(trimmed), fence[:1]) == "" {
				fence = ""
			}
			out.WriteString("\n")
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:3]
			out.WriteString("\n")
		default:
			out.WriteString(withoutSpans(line))
		}
	}
	return out.String()
}

// withoutSpans replaces each inline code span (a run of n backticks to the
// next run of exactly n) of one line with a space.
func withoutSpans(line string) string {
	var out strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			out.WriteByte(line[i])
			i++
			continue
		}
		n := 0
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		end := -1
		for j := i + n; j < len(line); {
			if line[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(line) && line[j+m] == '`' {
				m++
			}
			if m == n {
				end = j + m
				break
			}
			j += m
		}
		if end < 0 {
			out.WriteString(line[i : i+n])
			i += n
			continue
		}
		out.WriteString(" ")
		i = end
	}
	return out.String()
}
