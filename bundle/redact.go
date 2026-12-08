package bundle

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/baum-ai/baum/redact"
)

// Redact masks secrets and e-mail addresses in every bundle string field,
// after reference extraction (which runs against the unredacted bundle) and
// before the byte-fit pass and the hunk line cap it starts with. Each field
// is redacted as one text, so a secret spanning lines is found, and keeps its
// length and lines. The hunks of one file are redacted together, as the
// file's patch, so the engine follows a key that runs on from one hunk into
// the next (goredact v0.4.0 and later mask it in both); each hunk keeps its
// diff markers and its header's line ranges. Runs of base64 lines and
// base64 hunk headings are masked as key material too, a deliberate
// over-mask (redactPatches, base64Masks). A patch still holds the margin
// diff parsing keeps past the line cap, and the lines an earlier hunk of
// the file drops are read too, so a secret the cap runs through is masked
// as in the whole patch. MaskedSpanCount is the number of spans masked,
// e-mail addresses and base64 runs the engine left included. It counts the
// spans in the text Redact reads, each file's patch up to its last hunk's
// margin, so a secret spanning hunks counts once, and one only in lines the
// cap then drops counts too.
//
// Mentions are not rewritten: nothing in the bundle is posted to a code
// host as it is, and a field may hold code (a patch, a suggestion block, a
// prompt), where an "@" is an annotation, decorator or package scope. Text
// published to a code host has its mentions defanged where it is published.
//
// Every free-text or URL field is covered, including References[].Value —
// ReferenceAuthorshipDisclosure copies up to 80 trailing characters of raw
// text and an image/video reference copies the matched URL, so a secret
// masked in Body/Title could otherwise still surface here — and branch
// names, check names/URLs, requested-reviewer logins, comment paths and a
// session decision's title, summary, rationale, rejected alternative, evidence and
// files, none of which are structurally constrained enough to skip. SHA, ID
// and closed-enum fields (Kind, State, Role, Change, Outcome, a decision's
// Who, Category and Trigger, ...) are not redacted: they are not free text, and running
// secret detection on a hex SHA risks a false-positive match corrupting
// the hash a hunk/commit anchor resolves against. DiffURL is a generated
// hash fragment, reference Source is a fixed tag with a numeric comment ID,
// and AuthorAssociation is a GitHub enum; these also contain no
// user-authored text. ReviewConfig.Content (REVIEW.md) is likewise not
// redacted: unlike a PR body or comment, it has no audience but the review
// agent itself — it never displays to a human viewer — and the model can
// already read the same unredacted file directly off the checkout via its
// Read tool, so masking the bundled copy would only create an inconsistency
// between the two, not add any protection.
func Redact(ctx context.Context, bundle *Bundle, redactor *Redactor) error {
	total := 0
	redactField := func(s *string) error {
		redacted, count, err := redactor.RedactString(ctx, *s)
		if err != nil {
			return err
		}
		*s, total = redacted, total+count
		return nil
	}

	fields := []*string{&bundle.Repository, &bundle.PullRequest.AuthorLogin, &bundle.PullRequest.Title, &bundle.PullRequest.Body, &bundle.PullRequest.HeadRef, &bundle.PullRequest.BaseRef}
	for i := range bundle.PullRequest.RequestedReviewers {
		fields = append(fields, &bundle.PullRequest.RequestedReviewers[i])
	}
	for i := range bundle.PullRequest.Commits {
		fields = append(fields, &bundle.PullRequest.Commits[i].Subject)
	}
	for i := range bundle.Checks {
		fields = append(fields, &bundle.Checks[i].Name, &bundle.Checks[i].URL)
	}
	for i := range bundle.Conversation {
		fields = append(fields, &bundle.Conversation[i].AuthorLogin, &bundle.Conversation[i].Body, &bundle.Conversation[i].Path)
	}
	for i := range bundle.Threads {
		fields = append(fields, &bundle.Threads[i].Path, &bundle.Threads[i].URL)
	}
	for i := range bundle.References {
		fields = append(fields, &bundle.References[i].Value)
	}
	for i := range bundle.Context {
		item := &bundle.Context[i]
		fields = append(fields, &item.Key, &item.Title, &item.State, &item.URL, &item.Body)
	}
	for i := range bundle.Attachments {
		fields = append(fields, &bundle.Attachments[i].SourceURL, &bundle.Attachments[i].Alt, &bundle.Attachments[i].Heading)
		for j := range bundle.Attachments[i].SourceURLs {
			fields = append(fields, &bundle.Attachments[i].SourceURLs[j])
		}
		for j := range bundle.Attachments[i].Origins {
			fields = append(fields, &bundle.Attachments[i].Origins[j].ToolName)
		}
	}

	for i := range bundle.Truncated {
		fields = append(fields, &bundle.Truncated[i])
	}
	for i := range bundle.Diff {
		fields = append(fields, &bundle.Diff[i].Path, &bundle.Diff[i].OldPath)
	}
	masked, err := redactPatches(ctx, redactor, bundle.Diff)
	if err != nil {
		return err
	}
	total += masked
	for i := range bundle.Sessions {
		session := &bundle.Sessions[i]
		if session.Restricted {
			session.Validations, session.NotVerified, session.SetAside, session.ValidationUnavailable, session.ValidationEvents = nil, nil, nil, "", nil
		}
		fields = append(fields, &session.Title, &session.Branch, &session.Vendor, &session.ValidationUnavailable)
		for i := range session.ValidationEvents {
			fields = append(fields, &session.ValidationEvents[i].Summary)
		}
		if session.Validations != nil {
			for i := range *session.Validations {
				item := &(*session.Validations)[i]
				fields = append(fields, &item.Checked, &item.Caveats, &item.CommitLabel.Reason)
			}
		}
		for i := range session.NotVerified {
			fields = append(fields, &session.NotVerified[i].What)
		}
		for i := range session.SetAside {
			fields = append(fields, &session.SetAside[i].What, &session.SetAside[i].StatedReason)
		}
		for m := range session.Models {
			fields = append(fields, &session.Models[m])
		}
		for p := range session.Prompts {
			fields = append(fields, &session.Prompts[p].Text, &session.Prompts[p].Reply)
			for i := range session.Prompts[p].TouchedPaths {
				fields = append(fields, &session.Prompts[p].TouchedPaths[i])
			}
		}
		for e := range session.CommandEvents {
			for c := range session.CommandEvents[e].Commands {
				entry := &session.CommandEvents[e].Commands[c]
				fields = append(fields, &entry.Program, &entry.Target)
			}
		}
		if session.Decisions != nil {
			for d := range *session.Decisions {
				decision := &(*session.Decisions)[d]
				fields = append(fields, &decision.Title, &decision.Summary, &decision.Rationale, &decision.RejectedAlternative, &decision.Evidence)
				for f := range decision.Files {
					fields = append(fields, &decision.Files[f])
				}
			}
		}
	}

	if bundle.Previous != nil {
		for i := range bundle.Previous.Sections {
			section := &bundle.Previous.Sections[i]
			fields = append(fields, &section.Title)
			if len(section.Content) == 0 {
				continue
			}
			var content any
			if err := json.Unmarshal(section.Content, &content); err != nil {
				return err
			}
			// line is set for an element of a "lines" array, whose text is
			// redacted with its siblings' text.
			var redactContent func(value any, key string, line bool) (any, error)
			redactContent = func(value any, key string, line bool) (any, error) {
				switch value := value.(type) {
				case map[string]any:
					for childKey, child := range value {
						if _, text := child.(string); text && line && childKey == "text" {
							continue
						}
						// A behaviour step's evidence is an array of ev_ ids the
						// next document must carry verbatim; a decision's
						// evidence is one quoted string, which is scanned.
						if refs, ok := child.([]any); ok && childKey == "evidence" && allStrings(refs) {
							continue
						}
						redacted, err := redactContent(child, childKey, false)
						if err != nil {
							return nil, err
						}
						value[childKey] = redacted
					}
				case []any:
					if key == "lines" {
						// A code excerpt's lines are one text, so a secret
						// written across them is found as a whole.
						if err := redactLineTexts(ctx, redactor, value, &total); err != nil {
							return nil, err
						}
					}
					for i, child := range value {
						redacted, err := redactContent(child, key, key == "lines")
						if err != nil {
							return nil, err
						}
						value[i] = redacted
					}
				case string:
					// Preserve identifiers and closed vocabularies; free-text keys
					// (a decision's evidence, input, type) are scanned.
					if !strings.Contains("|id|hunks|refs|kind|tier|category|source|status|state|who|sha|session|event|", "|"+key+"|") {
						if err := redactField(&value); err != nil {
							return nil, err
						}
					}
					return value, nil
				}
				return value, nil
			}
			redacted, err := redactContent(content, "", false)
			if err != nil {
				return err
			}
			section.Content, err = json.Marshal(redacted)
			if err != nil {
				return err
			}
		}
	}
	for _, field := range fields {
		if err := redactField(field); err != nil {
			return err
		}
	}

	// An attachment's context is cut from the redacted body, so a cut never
	// parts a secret from the text that marks it as one.
	for i := range bundle.Attachments {
		bundle.Attachments[i].Context = contextAround(bundle.PullRequest.Body, bundle.Attachments[i].SourceURL)
	}

	bundle.MaskedSpanCount = total
	return nil
}

// redactLineTexts redacts the string text of each line object as one text.
func redactLineTexts(ctx context.Context, redactor *Redactor, lines []any, total *int) error {
	var texts []string
	var owners []map[string]any
	for _, raw := range lines {
		line, _ := raw.(map[string]any)
		if text, ok := line["text"].(string); ok {
			texts, owners = append(texts, text), append(owners, line)
		}
	}
	masked, count, err := redactor.RedactLines(ctx, texts)
	if err != nil {
		return err
	}
	for i, line := range owners {
		line["text"] = masked[i]
	}
	*total += count
	return nil
}

// Redactor masks bundle text with the redact package's engine, the one
// redaction configuration baum uses for input, output and logs. It is safe
// for concurrent use.
type Redactor struct {
	engine *redact.Engine
}

// NewRedactor returns a redactor with the process-wide engine
// (redact.Shared), compiling the redaction rules on first use.
func NewRedactor() (*Redactor, error) {
	engine, err := redact.Shared()
	if err != nil {
		return nil, err
	}
	return &Redactor{engine: engine}, nil
}

// RedactString masks every secret and e-mail address in s and returns the
// result with the number of spans masked, which the bundle reports as its
// masked-span count. Secrets are found over the whole text, so a key that
// spans lines is caught, and the result keeps the length and the lines of
// s: a patch keeps its line numbers. Mentions are left as written; a code
// host is protected from them where text is published, not here.
func (r *Redactor) RedactString(ctx context.Context, s string) (string, int, error) {
	if s == "" {
		return "", 0, nil
	}
	redacted, summary, err := r.engine.RedactContext(ctx, s)
	if err != nil {
		return "", 0, err
	}
	return redacted, summary.Findings, nil
}

// Find returns the spans RedactString masks in s, one per finding, so two
// secrets written side by side are told apart.
func (r *Redactor) Find(ctx context.Context, s string) ([]redact.Span, error) {
	return r.engine.FindContext(ctx, s)
}

// RedactLines redacts lines that read as one text, such as a code excerpt's
// lines, as their newline-joined text, so a secret written across several of
// them is found as a whole. It returns as many lines as it was given, each
// masked in place, and the spans masked in the joined text. A line may hold
// a newline itself: each is cut back out at its own offsets. Should the mask
// ever change the text's length, every line is masked whole instead.
func (r *Redactor) RedactLines(ctx context.Context, lines []string) ([]string, int, error) {
	joined := strings.Join(lines, "\n")
	if joined == "" {
		return append([]string(nil), lines...), 0, nil
	}
	redacted, count, err := r.RedactString(ctx, joined)
	if err != nil {
		return nil, 0, err
	}
	masked := make([]string, len(lines))
	if len(redacted) != len(joined) {
		for i, line := range lines {
			masked[i] = strings.Repeat("*", len(line))
		}
		return masked, count, nil
	}
	offset := 0
	for i, line := range lines {
		masked[i] = redacted[offset : offset+len(line)]
		offset += len(line) + 1
	}
	return masked, count, nil
}

func allStrings(values []any) bool {
	for _, value := range values {
		if _, ok := value.(string); !ok {
			return false
		}
	}
	return true
}
