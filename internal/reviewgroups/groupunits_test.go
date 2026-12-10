package reviewgroups

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/discovery"
)

// Groups saved before groups were units move onto units under their IDs,
// once: their versions and the person's choices stay.
func TestOpenMovesOlderGroupsOntoUnits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(appdbtest.TempDir(t), "state", "groups.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// An older database: groups and versions, no units.
	v := groupReview(t, "acme/demo", 1, ReviewedMember{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1})
	metadata, _ := json.Marshal(v.Metadata)
	for _, q := range []string{
		`DELETE FROM units`, `DELETE FROM unit_members`,
		`INSERT INTO groups(id,repository,name,members,stack,chain,created,updated,deleted) VALUES
('mine','acme/demo','Mine','[7,8]',0,'[]',1,2,0),
('stack','acme/demo','PR a','[2]',1,'[{"n":1,"h":"a","b":"main","a":"dev","s":"merged"},{"n":2,"p":1,"h":"b","b":"a","a":"dev"}]',3,4,0),
('dropped','acme/demo','PR e','[5,6]',1,'[]',5,6,9),
('dissolved','acme/demo','PR x','[11,12]',0,'[{"n":11,"h":"x","b":"main","a":"dev"},{"n":12,"p":11,"h":"y","b":"x","a":"dev"}]',7,8,9),
('gone','acme/demo','Old','[13,14]',0,'[]',7,8,9)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO versions(group_id,version,metadata,summary,document) VALUES('mine',1,?,'{}',?)`, metadata, []byte(v.Document)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	for range 2 {
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		var units, members int
		if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM units), (SELECT count(*) FROM unit_members)`).Scan(&units, &members); err != nil || units != 5 || members != 9 {
			t.Fatalf("units %d members %d %v", units, members, err)
		}
		_ = s.Close()
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	list, err := s.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("groups %+v %v", list, err)
	}
	stack, mine := list[0], list[1]
	if stack.ID != "stack" || !stack.Stack || stack.Name != "PR a" || !slices.Equal(stack.Members, []int{2}) || !slices.Equal(stack.Landed, []LandedMember{{1, StateMerged}}) {
		t.Fatalf("stack %+v", stack)
	}
	if mine.ID != "mine" || mine.Stack || mine.Name != "Mine" || !slices.Equal(mine.Members, []int{7, 8}) {
		t.Fatalf("mine %+v", mine)
	}
	if latest, err := s.Latest(ctx, "mine"); err != nil || latest.Metadata.Version != 1 {
		t.Fatalf("the group's version: %+v %v", latest.Metadata, err)
	}
	if summaries, err := s.Summaries(ctx); err != nil || summaries["mine"].VersionCount != 1 {
		t.Fatalf("summaries %+v %v", summaries, err)
	}
	for id, scoper := range map[string]string{"mine": ScoperManual, "stack": ScoperStack} {
		if u, err := s.Unit(ctx, id); err != nil || u.Scoper != scoper {
			t.Fatalf("unit %s: %+v %v", id, u, err)
		}
	}
	if _, err := s.Unit(ctx, "dropped"); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("a deleted group's unit: %v", err)
	}
	// A dissolved stack stays the stack scoper's, a deleted group the person's.
	for id, scoper := range map[string]string{"dropped": ScoperStack, "dissolved": ScoperStack, "gone": ScoperManual} {
		var got string
		if err := s.db.QueryRow(`SELECT scoper FROM units WHERE id=? AND deleted>0`, id).Scan(&got); err != nil || got != scoper {
			t.Fatalf("deleted %s: %q %v", id, got, err)
		}
	}
	// Groups are not among the scopers' units.
	if units, err := s.Units(ctx, "acme/demo", ""); err != nil || len(units) != 0 {
		t.Fatalf("units %+v %v", units, err)
	}
	if units, err := s.UnitsOfPullRequest(ctx, "acme/demo", 7); err != nil || len(units) != 0 {
		t.Fatalf("units of #7 %+v %v", units, err)
	}
	// The stack the person deleted still keeps its pull requests out of
	// stacks, and the person's group its own.
	if _, err := s.SyncStacks(ctx, "acme/demo", []discovery.PullRequest{open(5, "e", "main"), open(6, "f", "e"), open(7, "g", "main"), open(8, "h", "g")}, nil); err != nil {
		t.Fatal(err)
	}
	if list, err := s.List(ctx); err != nil || len(list) != 1 {
		t.Fatalf("a deleted or person's pull request formed a stack: %+v %v", list, err)
	}
}

// The stack scoper saves each stack group as its unit under the group's ID;
// the person changing it makes it theirs, which no stack sync changes, and a
// dissolved stack's unit is removed.
func TestStackGroupsAreTheStackScopersUnits(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	prs := []discovery.PullRequest{open(1, "a", "main"), open(2, "b", "a"), open(3, "c", "b")}
	if _, err := s.SyncStacks(ctx, "acme/demo", prs, nil); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("groups %+v %v", list, err)
	}
	u, err := s.Unit(ctx, list[0].ID)
	if err != nil || u.Scoper != ScoperStack || u.Title != "PR a" || !slices.Equal(u.PullRequests(), []int{1, 2, 3}) {
		t.Fatalf("stack unit %+v %v", u, err)
	}
	if u.Members[1].Method != MethodStacked || u.Members[1].Reason != "Based on #1's branch." {
		t.Fatalf("member %+v", u.Members[1])
	}
	if g, unit, err := s.Reviewable(ctx, u.ID); err != nil || unit != nil || !g.Stack {
		t.Fatalf("a stack is reviewable as a group: %+v %v %v", g, unit, err)
	}
	// A member merged: the unit keeps the open ones.
	if _, err := s.SyncStacks(ctx, "acme/demo", prs[1:], []discovery.Observation{{Number: 1, State: "MERGED"}}); err != nil {
		t.Fatal(err)
	}
	if u, err = s.Unit(ctx, u.ID); err != nil || !slices.Equal(u.PullRequests(), []int{2, 3}) || u.updated.IsZero() {
		t.Fatalf("after a merge %+v %v", u, err)
	}

	name := "Mine now"
	if _, err := s.Update(ctx, u.ID, &name, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncStacks(ctx, "acme/demo", prs[1:], nil); err != nil {
		t.Fatal(err)
	}
	if u, err = s.Unit(ctx, u.ID); err != nil || u.Scoper != ScoperManual || u.Title != name || !slices.Equal(u.PullRequests(), []int{2, 3}) || u.Members[0].Method != MethodPicked {
		t.Fatalf("taken over %+v %v", u, err)
	}
	if list, err := s.List(ctx); err != nil || len(list) != 1 || list[0].Stack {
		t.Fatalf("the person's group formed a stack again: %+v %v", list, err)
	}

	// A stack that dissolves removes its unit.
	other := []discovery.PullRequest{open(4, "d", "main"), open(5, "e", "d")}
	if _, err := s.SyncStacks(ctx, "acme/demo", append(prs[1:], other...), nil); err != nil {
		t.Fatal(err)
	}
	stacks, err := s.Units(ctx, "acme/demo", ScoperStack)
	if err != nil || len(stacks) != 1 {
		t.Fatalf("stack units %+v %v", stacks, err)
	}
	if _, err := s.SyncStacks(ctx, "acme/demo", prs[1:], nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Unit(ctx, stacks[0].ID); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("a dissolved stack's unit: %v", err)
	}
	// A unit of another scoper changes as a unit (edit_test.go), and is not a
	// group to delete.
	saved, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Work", Members: []Member{{Ref: PullRequestRef(9)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, saved[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a session unit was deleted as a group: %v", err)
	}
}

// Units of the issue scopers stored under their earlier names
// (repos.RenamedUnitScopers) move to the current names when the store
// opens, once, under their IDs: their members, choices and saved reviews
// stay theirs.
func TestOpenRenamesTheIssueScopersUnits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(appdbtest.TempDir(t), "state", "groups.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := s.ReplaceUnits(ctx, "acme/demo", "linear_issue", []Unit{{Title: "Issue", Members: pullMembers(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.ReplaceUnits(ctx, "acme/demo", "linear_project", []Unit{{Title: "Project", Members: pullMembers(1, 2, 3)}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Session", Members: pullMembers(4)}})
	if err != nil {
		t.Fatal(err)
	}
	v := groupReview(t, "acme/demo", 1, ReviewedMember{Number: 1, HeadSHA: "aaaaaaa", ReviewVersion: 1})
	metadata, _ := json.Marshal(v.Metadata)
	for _, q := range []string{
		`UPDATE units SET choice='"Issue" (Linear issue) was chosen over it. A Linear issue wins over its project.', chosen=0 WHERE scoper='linear_project'`,
		`UPDATE units SET choice='Chosen over "Project" (Linear project).' WHERE scoper='linear_issue'`,
		`INSERT INTO units(id,repository,scoper,taken_from,kind,title,intent,reasons,created,updated) VALUES('mine','acme/demo','manual','linear_project','','Mine','','[]',1,1)`,
		// A unit title quoting a rule is left as written.
		`UPDATE units SET choice='Chosen over "A Linear issue wins over its project." (session).' WHERE scoper='session'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO versions(group_id,version,metadata,summary,document) VALUES(?,1,?,'{}',?)`, issue[0].ID, metadata, []byte(v.Document)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	for range 2 {
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		var earlier int
		if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM units WHERE scoper LIKE 'linear%' OR taken_from LIKE 'linear%' OR choice LIKE '%(Linear%')
 + (SELECT count(*) FROM unit_members WHERE added_by LIKE 'linear%')`).Scan(&earlier); err != nil || earlier != 0 {
			t.Fatal(earlier, err)
		}
		for scoper, want := range map[string]Unit{"issue": issue[0], "project": project[0], "session": session[0]} {
			got, err := s.Units(ctx, "acme/demo", scoper)
			if err != nil || len(got) != 1 || got[0].ID != want.ID || len(got[0].Members) != len(want.Members) ||
				slices.ContainsFunc(got[0].Members, func(m Member) bool { return m.AddedBy != scoper }) {
				t.Fatalf("%s units %+v %v", scoper, got, err)
			}
		}
		for id, want := range map[string]string{project[0].ID: `"Issue" (issue) was chosen over it. An issue wins over its project.`,
			issue[0].ID: `Chosen over "Project" (project).`, session[0].ID: `Chosen over "A Linear issue wins over its project." (session).`} {
			var choice string
			if err := s.db.QueryRow(`SELECT choice FROM units WHERE id=?`, id).Scan(&choice); err != nil || choice != want {
				t.Fatalf("%q %v", choice, err)
			}
		}
		var taken string
		if err := s.db.QueryRow(`SELECT taken_from FROM units WHERE id='mine'`).Scan(&taken); err != nil || taken != "project" {
			t.Fatal(taken, err)
		}
		if versions, err := s.Versions(ctx, issue[0].ID); err != nil || len(versions) != 1 {
			t.Fatalf("saved reviews %+v %v", versions, err)
		}
		_ = s.Close()
	}
}
