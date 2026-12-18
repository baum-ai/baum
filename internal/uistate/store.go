// Package uistate keeps the person's inbox bookkeeping and review drafts in
// the application database, independently of a browser's loopback origin.
package uistate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/inboxes"
)

// KeepReviews is how many pull requests' pending reviews are retained.
const KeepReviews = 200

// MaxReviewComments is how many comments one pending review holds.
const MaxReviewComments = 100

// KeepSent is how many sent reviews a pull request's record keeps.
const KeepSent = 20

// MaxTabs is how many saved Pull requests tabs the filters document holds.
const MaxTabs = 20

var ErrInvalid = errors.New("invalid saved UI state")
var ErrUnreadable = errors.New("saved UI state is unreadable")
var clientKey = regexp.MustCompile(`^[A-Za-z0-9_-]{12,64}$`)
var mutationKey = regexp.MustCompile(`^([A-Za-z0-9_-]{12,64}):([1-9][0-9]{0,15})$`)
var dayKey = regexp.MustCompile(`^[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}$`)
var filterPage = regexp.MustCompile(`^(inbox|pulls|(inbox|tab):[0-9a-f]{32})$`)
var tabID = regexp.MustCompile(`^[0-9a-f]{32}$`)
var tabView = regexp.MustCompile(`^(open|history)$`)
var pullKey = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+){1,2}#[1-9][0-9]*$`)
var commentID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var headSHA = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

type Record struct {
	Revision int               `json:"revision"`
	Value    json.RawMessage   `json:"value"`
	Clients  map[string]uint64 `json:"clients"`
}
type retained struct {
	Record
	At int64 `json:"at"`
}
type StaleError struct{ Current Record }

func (e *StaleError) Error() string { return "Saved state changed in another window." }

type Store struct {
	Path string
	Now  func() time.Time
}

func valid(kind, key string) bool {
	switch kind {
	case "inbox", "tour", "filters", "activity":
		return key == ""
	case "review":
		return len(key) <= 300 && pullKey.MatchString(key)
	}
	return false
}

// keep is how many records a keyed kind retains, the latest saved first; 0
// for a kind that is one record.
func keep(kind string) int {
	switch kind {
	case "review":
		return KeepReviews
	}
	return 0
}
func empty() Record { return Record{Value: json.RawMessage("null")} }
func decode(raw []byte, kind, key string) (Record, error) {
	if len(raw) == 0 {
		return empty(), nil
	}
	var record Record
	if keep(kind) > 0 {
		records, err := keyedRecords(raw, kind)
		if err != nil {
			return Record{}, err
		}
		item, found := records[key]
		if !found {
			return empty(), nil
		}
		record = item.Record
	} else if json.Unmarshal(raw, &record) != nil {
		return Record{}, ErrUnreadable
	}
	if validRecord(kind, record) != nil {
		// Filters are only how pages were last narrowed: a document in an
		// older shape reads as none, and the next save replaces it.
		if kind == "filters" {
			record.Value = json.RawMessage("null")
			return record, nil
		}
		return Record{}, ErrUnreadable
	}
	return record, nil
}

// keyedRecords reads a keyed kind's records. A record that is not valid is
// left out, so it reads as never saved and the next save replaces it, instead
// of making every other record unreadable. Only a row that is not a JSON
// object of records is unreadable.
func keyedRecords(raw []byte, kind string) (map[string]retained, error) {
	var items map[string]json.RawMessage
	if json.Unmarshal(raw, &items) != nil || items == nil {
		return nil, ErrUnreadable
	}
	records := make(map[string]retained, len(items))
	for key, data := range items {
		var item struct {
			Record
			At *int64 `json:"at"`
		}
		if !valid(kind, key) || json.Unmarshal(data, &item) != nil || item.At == nil || validRecord(kind, item.Record) != nil {
			continue
		}
		records[key] = retained{item.Record, *item.At}
	}
	return records, nil
}
func (s *Store) Read(kind, key string) (Record, error) {
	if !valid(kind, key) {
		return Record{}, ErrInvalid
	}
	raw, err := appdb.Read(s.Path, "ui", kind)
	if errors.Is(err, fs.ErrNotExist) {
		return empty(), nil
	}
	if err != nil {
		return Record{}, err
	}
	return decode(raw, kind, key)
}

// Records reads every valid record of a keyed kind, by key: none when there
// are none. An invalid record is left out.
func (s *Store) Records(kind string) (map[string]Record, error) {
	if keep(kind) == 0 {
		return nil, ErrInvalid
	}
	raw, err := appdb.Read(s.Path, "ui", kind)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(raw) == 0) {
		return map[string]Record{}, nil
	}
	if err != nil {
		return nil, err
	}
	// An invalid record reads as never saved, as Read and Replace read it.
	kept, err := keyedRecords(raw, kind)
	if err != nil {
		return nil, err
	}
	records := make(map[string]Record, len(kept))
	for key, item := range kept {
		records[key] = item.Record
	}
	return records, nil
}
func validRecord(kind string, record Record) error {
	if record.Revision < 1 || record.Clients == nil || validate(kind, record.Value) != nil {
		return ErrUnreadable
	}
	for client, sequence := range record.Clients {
		if !clientKey.MatchString(client) || sequence == 0 {
			return ErrUnreadable
		}
	}
	return nil
}
func (s *Store) Replace(kind, key string, revision int, mutation string, value json.RawMessage) (Record, error) {
	match := mutationKey.FindStringSubmatch(mutation)
	if !valid(kind, key) || revision < 0 || len(match) != 3 || validate(kind, value) != nil {
		return Record{}, ErrInvalid
	}
	sequence, err := strconv.ParseUint(match[2], 10, 64)
	if err != nil {
		return Record{}, ErrInvalid
	}
	client := match[1]
	var next Record
	err = appdb.Update(s.Path, "ui", kind, func(raw []byte) ([]byte, error) {
		current, err := decode(raw, kind, key)
		if err != nil {
			return nil, err
		}
		// One client submits batches in order. Its high-water mark acknowledges
		// every committed batch without evicting retries after later keystrokes.
		if sequence <= current.Clients[client] {
			next = current
			return raw, nil
		}
		if current.Revision != revision {
			return nil, &StaleError{current}
		}
		clients := maps.Clone(current.Clients)
		if clients == nil {
			clients = map[string]uint64{}
		}
		clients[client] = sequence
		next = Record{Revision: revision + 1, Value: value, Clients: clients}
		if keep(kind) == 0 {
			return json.Marshal(next)
		}
		records := map[string]retained{}
		if len(raw) != 0 {
			var err error
			if records, err = keyedRecords(raw, kind); err != nil {
				return nil, err
			}
		}
		now := time.Now()
		if s.Now != nil {
			now = s.Now()
		}
		at := now.UnixNano()
		// Write order, not a wall clock jump, decides which drafts are retained.
		for _, record := range records {
			if record.At >= at {
				at = record.At + 1
			}
		}
		records[key] = retained{next, at}
		keys := make([]string, 0, len(records))
		for k := range records {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := records[keys[i]], records[keys[j]]
			if a.At == b.At {
				return keys[i] < keys[j]
			}
			return a.At > b.At
		})
		for _, k := range keys[min(keep(kind), len(keys)):] {
			delete(records, k)
		}
		return json.Marshal(records)
	})
	return next, err
}

// Values are bounded typed records, not an arbitrary filesystem or settings API.
func validate(kind string, raw []byte) error {
	if len(raw) == 0 || len(raw) > 384<<10 {
		return ErrInvalid
	}
	switch kind {
	case "inbox":
		var value struct {
			Day  *string `json:"day"`
			Seen *map[string]*struct {
				Kind       *string  `json:"kind"`
				Title      *string  `json:"title"`
				Repository *string  `json:"repository"`
				Number     *int     `json:"number"`
				Minutes    *float64 `json:"minutes"`
				Cleared    *int64   `json:"cleared"`
			} `json:"seen"`
			Snoozed *map[string]*int64  `json:"snoozed"`
			Held    *map[string]*string `json:"held"`
			// Archived is absent from records saved before archiving existed.
			Archived map[string]*int64 `json:"archived"`
			// Steps are the after-merge steps ticked done, by pull request,
			// each by its text; absent from records saved before them.
			Steps map[string][]*string `json:"steps"`
		}
		if json.Unmarshal(raw, &value) != nil || value.Day == nil || !dayKey.MatchString(*value.Day) || value.Seen == nil || value.Snoozed == nil || value.Held == nil || len(*value.Seen) > 2000 || len(*value.Snoozed) > 2000 || len(*value.Held) > 2000 || len(value.Archived) > 2000 || len(value.Steps) > 2000 {
			return ErrInvalid
		}
		if _, err := time.Parse("2006-1-2", *value.Day); err != nil {
			return ErrInvalid
		}
		for key, item := range *value.Seen {
			if len(key) > 300 || item == nil || item.Number == nil || *item.Number < 1 || item.Kind == nil || item.Repository == nil || *item.Repository == "" || len(*item.Repository) > 255 || item.Title == nil || len(*item.Title) > 4096 {
				return ErrInvalid
			}
			switch *item.Kind {
			case "review", "merge", "fix", "update", "clone", "setup":
			default:
				return ErrInvalid
			}
		}
		for key, until := range *value.Snoozed {
			if len(key) > 300 || until == nil || *until < 0 {
				return ErrInvalid
			}
		}
		for key, head := range *value.Held {
			if len(key) > 300 || head == nil || len(*head) > 128 {
				return ErrInvalid
			}
		}
		for key, at := range value.Archived {
			if len(key) > 300 || at == nil || *at < 0 {
				return ErrInvalid
			}
		}
		for key, done := range value.Steps {
			if len(key) > 300 || len(done) > 20 {
				return ErrInvalid
			}
			for _, text := range done {
				if text == nil || *text == "" || len(*text) > 2000 {
					return ErrInvalid
				}
			}
		}
	case "review":
		var value struct {
			Comments *[]*reviewComment `json:"comments"`
			Note     *string           `json:"note"`
			// Absent from a record saved before sent reviews were kept.
			Sent []*struct {
				URL   *string `json:"url"`
				Event *string `json:"event"`
				// Unit is the review unit an approval was given through;
				// one not posted to GitHub has no URL.
				Unit *struct {
					ID    *string `json:"id"`
					Title *string `json:"title"`
				} `json:"unit"`
				At       *int64  `json:"at"`
				Note     *string `json:"note"`
				Comments *[]*struct {
					Title *string `json:"title"`
					Where *string `json:"where"`
					Body  *string `json:"body"`
				} `json:"comments"`
			} `json:"sent"`
		}
		if json.Unmarshal(raw, &value) != nil || value.Comments == nil || value.Note == nil || len(*value.Comments) > MaxReviewComments || len(*value.Note) > 64<<10 || len(value.Sent) > KeepSent {
			return ErrInvalid
		}
		for _, sent := range value.Sent {
			if sent != nil && sent.Unit != nil && (sent.Unit.ID == nil || *sent.Unit.ID == "" || len(*sent.Unit.ID) > 128 || sent.Unit.Title == nil || len(*sent.Unit.Title) > 1024) {
				return ErrInvalid
			}
			// A review not on GitHub has no URL: only an approval through a unit.
			if sent == nil || sent.URL == nil || (*sent.URL == "" && sent.Unit == nil) || (*sent.URL != "" && !strings.HasPrefix(*sent.URL, "https://")) || len(*sent.URL) > 2048 || sent.Event == nil || sent.At == nil || *sent.At < 0 || sent.Note == nil || len(*sent.Note) > 64<<10 || sent.Comments == nil || len(*sent.Comments) > MaxReviewComments {
				return ErrInvalid
			}
			switch *sent.Event {
			case "APPROVE", "COMMENT", "REQUEST_CHANGES":
			default:
				return ErrInvalid
			}
			for _, comment := range *sent.Comments {
				if comment == nil || comment.Title == nil || len(*comment.Title) > 1024 || comment.Where == nil || len(*comment.Where) > 512 || comment.Body == nil || len(*comment.Body) > 64<<10 {
					return ErrInvalid
				}
			}
		}
		ids := map[string]bool{}
		for _, comment := range *value.Comments {
			if comment == nil || checkReviewComment(*comment) != nil || ids[*comment.ID] {
				return ErrInvalid
			}
			ids[*comment.ID] = true
		}
	case "filters":
		var value struct {
			Pages *map[string]*string `json:"pages"`
			Sorts map[string]*string  `json:"sorts"`
			Tabs  []struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				View  string `json:"view"`
				Query string `json:"query"`
				Sort  string `json:"sort"`
			} `json:"tabs"`
			Features struct {
				Views    []string `json:"views"`
				People   []string `json:"people"`
				HideSelf bool     `json:"hide_self"`
			} `json:"features"`
		}
		if json.Unmarshal(raw, &value) != nil || value.Pages == nil || len(*value.Pages) > 64 || len(value.Sorts) > 64 || len(value.Tabs) > MaxTabs || len(value.Features.Views) > 20 || len(value.Features.People) > 200 {
			return ErrInvalid
		}
		for _, listed := range slices.Concat(value.Features.Views, value.Features.People) {
			if listed == "" || !inboxes.ValidQuery(listed) {
				return ErrInvalid
			}
		}
		for page, sort := range value.Sorts {
			if !filterPage.MatchString(page) || sort == nil || !inboxes.ValidSort(*sort) {
				return ErrInvalid
			}
		}
		for page, query := range *value.Pages {
			if !filterPage.MatchString(page) || query == nil || !inboxes.ValidQuery(*query) {
				return ErrInvalid
			}
		}
		ids := map[string]bool{}
		for _, tab := range value.Tabs {
			name := strings.TrimSpace(tab.Name)
			if !tabID.MatchString(tab.ID) || ids[tab.ID] || name == "" || name != tab.Name || utf8.RuneCountInString(name) > 40 || !tabView.MatchString(tab.View) || !inboxes.ValidQuery(tab.Query) || !inboxes.ValidSort(tab.Sort) {
				return ErrInvalid
			}
			ids[tab.ID] = true
		}
	case "activity":
		var value struct {
			PRs *map[string]*struct {
				At   *int64 `json:"at"`
				Last *struct {
					Head       *string            `json:"head"`
					Versions   *int               `json:"versions"`
					Unresolved *int               `json:"unresolved"`
					Review     *string            `json:"review"`
					Updated    *string            `json:"updated"`
					Answers    map[string]*string `json:"answers"`
				} `json:"last"`
				Unread map[string]*int `json:"unread"`
			} `json:"prs"`
		}
		if json.Unmarshal(raw, &value) != nil || value.PRs == nil || len(*value.PRs) > 2000 {
			return ErrInvalid
		}
		for key, pr := range *value.PRs {
			if len(key) > 300 || pr == nil || pr.At == nil || *pr.At < 0 || pr.Last == nil || len(pr.Unread) > 16 {
				return ErrInvalid
			}
			last := pr.Last
			if last.Head == nil || len(*last.Head) > 128 || last.Versions == nil || *last.Versions < 0 || last.Unresolved == nil || *last.Unresolved < 0 || last.Review == nil || len(*last.Review) > 64 || last.Updated == nil || len(*last.Updated) > 64 || len(last.Answers) > 100 {
				return ErrInvalid
			}
			for id, at := range last.Answers {
				if len(id) > 128 || at == nil || len(*at) > 64 {
					return ErrInvalid
				}
			}
			for kind, n := range pr.Unread {
				if len(kind) > 32 || n == nil || *n < 0 {
					return ErrInvalid
				}
			}
		}
	case "tour":
		var value struct {
			Seen *bool `json:"seen"`
		}
		if json.Unmarshal(raw, &value) != nil || value.Seen == nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

// reviewComment is one comment of a pending review as the review record
// holds it.
type reviewComment struct {
	ID     *string `json:"id"`
	Target *struct {
		Kind  *string `json:"kind"`
		ID    *string `json:"id"`
		Title *string `json:"title"`
	} `json:"target"`
	Body  *string `json:"body"`
	Place *struct {
		Path      *string `json:"path"`
		Line      *int    `json:"line"`
		Side      *string `json:"side"`
		StartLine *int    `json:"start_line"`
	} `json:"place"`
	Head    *string `json:"head"`
	Created *int64  `json:"created"`
}

// MaxCommentBody is the longest body, in bytes, of a pending review comment.
const MaxCommentBody = 64 << 10

// checkReviewComment refuses a comment a review record does not hold, saying
// why; each reason wraps ErrInvalid.
func checkReviewComment(c reviewComment) error {
	refuse := func(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }
	if c.ID == nil || !commentID.MatchString(*c.ID) {
		return refuse("a comment's id is 1 to 64 letters, digits, - or _")
	}
	if c.Body == nil || strings.TrimSpace(*c.Body) == "" || len(*c.Body) > MaxCommentBody {
		return refuse(fmt.Sprintf("a comment's body is text that is not blank, of at most %d bytes", MaxCommentBody))
	}
	if c.Head == nil || (*c.Head != "" && !headSHA.MatchString(*c.Head)) {
		return refuse("a comment's head is empty or a commit's hex id")
	}
	if c.Created == nil || *c.Created < 0 {
		return refuse("a comment's creation time is not negative")
	}
	target := c.Target
	if target == nil || target.Kind == nil || target.ID == nil || target.Title == nil || len(*target.ID) > 4096 || len(*target.Title) > 1024 {
		return refuse("a comment's target has a kind, an id of at most 4096 bytes and a title of at most 1024")
	}
	switch *target.Kind {
	case "general":
	case "section", "risk", "file", "tile":
		if *target.ID == "" {
			return refuse("a section, risk, file or tile target names its id")
		}
	default:
		return refuse("a comment's target is general, section, risk, file or tile")
	}
	if place := c.Place; place != nil {
		if place.Path == nil || *place.Path == "" || len(*place.Path) > 4096 || place.Line == nil || *place.Line < 1 || place.Side == nil || (*place.Side != "RIGHT" && *place.Side != "LEFT") || (place.StartLine != nil && (*place.StartLine < 1 || *place.StartLine >= *place.Line)) {
			return refuse("a comment's place is a file's path, a line from 1, the side RIGHT or LEFT, and a start line before the line")
		}
	}
	return nil
}

// CheckReviewComment refuses a pending review comment ({id, target, body,
// place, head, created}) that a review record would not hold, saying why;
// the error wraps ErrInvalid. Whether its id is unused in the review is the
// caller's to check.
func CheckReviewComment(comment json.RawMessage) error {
	var c reviewComment
	if json.Unmarshal(comment, &c) != nil {
		return fmt.Errorf("%w: a comment is a JSON object", ErrInvalid)
	}
	return checkReviewComment(c)
}
