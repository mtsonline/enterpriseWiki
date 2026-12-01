package acl

import (
	"context"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/identity"
)

func id(v int64) *int64 { return &v }

// Tree: 1 -> 2 -> 3, and 4 (separate root). Rules by the system (no
// grantor), so they apply in full.
func snap() *snapshot {
	sn := &snapshot{
		ancestors: map[int64][]int64{1: {1}, 2: {1, 2}, 3: {1, 2, 3}, 4: {4}},
		deleted:   map[int64]bool{},
		rules: map[int64][]Rule{
			1: {{ID: 1, CategoryID: 1, SubjectType: "guest", Permissions: View},
				{ID: 2, CategoryID: 1, SubjectType: "group", SubjectID: id(10), Permissions: View | Edit}},
			2: {{ID: 3, CategoryID: 2, SubjectType: "user", SubjectID: id(5), Permissions: Manage}},
			4: {{ID: 4, CategoryID: 4, SubjectType: "role", SubjectID: id(7), Permissions: All}},
		},
		elems:    map[int64]*elemInfo{},
		grantors: map[int64]*identity.Principal{},
	}
	sn.resolve()
	return sn
}

func TestPerms(t *testing.T) {
	s := &Service{}
	sn := snap()
	member := &identity.Principal{UserID: 5, Groups: []int64{10}}
	cases := []struct {
		name string
		p    *identity.Principal
		cat  int64
		want Perm
	}{
		{"guest sees first level", nil, 1, View},
		{"own rules of 2 replace those of 1 for guests", nil, 2, None},
		{"own rules of 2 replace those of 1 for the group", &identity.Principal{UserID: 8, Groups: []int64{10}}, 2, None},
		{"the manager of 2 has only Manage there", member, 2, Manage},
		{"the manager of 2 has everything below", member, 3, All},
		{"3 has no rules: those of 2 apply", &identity.Principal{UserID: 8, Groups: []int64{10}}, 3, None},
		{"role on other root", &identity.Principal{UserID: 9, Roles: []int64{7}}, 4, All},
		{"no rule, no access", &identity.Principal{UserID: 9}, 3, None},
		{"admin", &identity.Principal{UserID: 1, IsAdmin: true}, 3, All},
		{"unknown category", member, 99, None},
		{"api key mask", &identity.Principal{UserID: 5, Groups: []int64{10}, Via: "apikey", KeyPerms: int(View)}, 3, View},
		{"api key subtree", &identity.Principal{UserID: 5, Groups: []int64{10}, Via: "apikey", KeyPerms: int(All), KeyCategory: 2}, 1, None},
	}
	for _, c := range cases {
		if got := s.perms(sn, c.p, c.cat); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got.Strings(), c.want.Strings())
		}
	}
	sn.deleted[2] = true
	if got := s.perms(sn, member, 3); got != None {
		t.Errorf("trashed subtree still accessible: %v", got.Strings())
	}
}

// TestGrantorLimits: a rule never gives more than its grantor has at its
// place, now; rules given on from there shrink too; cycles give nothing;
// a rule of a deleted grantor applies as it was fixed then.
func TestGrantorLimits(t *testing.T) {
	s := &Service{}
	anna := &identity.Principal{UserID: 20}                                       // manages 1 by a rule of the system
	bert := &identity.Principal{UserID: 21}                                       // reader on 1 only, gave himself and Carl more on 2
	carl := &identity.Principal{UserID: 22}                                       // got edit on 3 from Bert
	dora := &identity.Principal{UserID: 23}                                       // got view on 3 from Anna
	eve, fred := &identity.Principal{UserID: 24}, &identity.Principal{UserID: 25} // give each other
	admin := &identity.Principal{UserID: 1, IsAdmin: true}
	build := func(annaManages bool) *snapshot {
		annaPerms := View | Manage
		if !annaManages {
			annaPerms = View
		}
		sn := &snapshot{
			ancestors: map[int64][]int64{1: {1}, 2: {1, 2}, 3: {1, 2, 3}, 4: {4}, 5: {4, 5}},
			deleted:   map[int64]bool{},
			rules: map[int64][]Rule{
				1: {{ID: 1, CategoryID: 1, SubjectType: "user", SubjectID: id(20), Permissions: annaPerms},
					{ID: 2, CategoryID: 1, SubjectType: "user", SubjectID: id(21), Permissions: View}},
				2: {{ID: 3, CategoryID: 2, SubjectType: "user", SubjectID: id(21), Permissions: All, GrantedBy: id(21)},
					{ID: 4, CategoryID: 2, SubjectType: "user", SubjectID: id(22), Permissions: View | Edit, GrantedBy: id(20)}},
				3: {{ID: 5, CategoryID: 3, SubjectType: "user", SubjectID: id(22), Permissions: View | Edit, GrantedBy: id(22)},
					{ID: 6, CategoryID: 3, SubjectType: "user", SubjectID: id(23), Permissions: View, GrantedBy: id(20)},
					{ID: 7, CategoryID: 3, SubjectType: "user", SubjectID: id(30), Permissions: View, GrantorGone: true}},
				4: {{ID: 8, CategoryID: 4, SubjectType: "user", SubjectID: id(24), Permissions: View, GrantedBy: id(25)},
					{ID: 9, CategoryID: 4, SubjectType: "user", SubjectID: id(25), Permissions: View, GrantedBy: id(24)}},
				5: {{ID: 10, CategoryID: 5, SubjectType: "user", SubjectID: id(24), Permissions: All, GrantedBy: id(1)}},
			},
			elems:    map[int64]*elemInfo{},
			grantors: map[int64]*identity.Principal{20: anna, 21: bert, 22: carl, 24: eve, 25: fred, 1: admin},
		}
		sn.resolve()
		return sn
	}
	sn := build(true)
	checks := []struct {
		name string
		p    *identity.Principal
		cat  int64
		want Perm
	}{
		{"Bert gave himself everything on 2, but he had nothing there", bert, 2, None},
		{"Carl: View and Edit on 2 from Anna (who manages 1, so everything on 2)", carl, 2, View | Edit},
		{"Carl gave himself View and Edit on 3: the own rules of 3 replace his rights from 2, so a rule of his own gives him nothing", carl, 3, None},
		{"Dora: View on 3 from Anna", dora, 3, View},
		{"the rule of a deleted grantor applies as it was fixed", &identity.Principal{UserID: 30}, 3, View},
		{"Eve and Fred give each other: nothing", eve, 4, None},
		{"a rule of an administrator applies in full", eve, 5, All},
	}
	for _, c := range checks {
		if got := s.perms(sn, c.p, c.cat); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got.Strings(), c.want.Strings())
		}
	}
	// Anna no longer manages 1: what she gave below shrinks with her, now
	sn = build(false)
	if got := s.perms(sn, carl, 2); got != None {
		t.Errorf("Carl keeps the rule of Anna on 2: %v", got.Strings())
	}
	if got := s.perms(sn, dora, 3); got != None {
		t.Errorf("Dora keeps the rule of Anna on 3: %v", got.Strings())
	}
	if r := sn.rules[2][1]; !r.Limited || r.Effective != None {
		t.Errorf("the rule is not marked as limited: %+v", r)
	}
	// an unknown grantor (cannot happen with the foreign key) gives nothing
	sn = build(true)
	delete(sn.grantors, 20)
	sn.resolve()
	if got := s.perms(sn, dora, 3); got != None {
		t.Errorf("the rule of an unknown grantor applies: %v", got.Strings())
	}
}

// TestElementRulesReplace: rules of an element replace those of its
// category; managers keep theirs; an element rule never gives more than its
// grantor has on the element.
func TestElementRulesReplace(t *testing.T) {
	s := &Service{}
	sn := snap()
	reader := &identity.Principal{UserID: 8, Groups: []int64{10}}
	sn.elems[100] = &elemInfo{cat: 1, rules: []ElementRule{
		{ID: 1, ElementID: 100, SubjectType: "user", SubjectID: id(9), Permissions: View},
		{ID: 2, ElementID: 100, SubjectType: "user", SubjectID: id(11), Permissions: View | Edit, GrantedBy: id(8)}}}
	sn.grantors[8] = reader
	sn.resolve()
	if got := s.elemPerms(sn, reader, 100, 1); got != None {
		t.Errorf("the rules of the category still apply to the element: %v", got.Strings())
	}
	if got := s.elemPerms(sn, &identity.Principal{UserID: 9}, 100, 1); got != View {
		t.Errorf("the element rule: %v", got.Strings())
	}
	// the grantor has nothing on the element any more (its rules replace his)
	if got := s.elemPerms(sn, &identity.Principal{UserID: 11}, 100, 1); got != None {
		t.Errorf("an element rule gives more than its grantor has: %v", got.Strings())
	}
	// a manager of the category above keeps everything
	sn.elems[101] = &elemInfo{cat: 3, rules: []ElementRule{{ID: 3, ElementID: 101, SubjectType: "user", SubjectID: id(9), Permissions: View}}}
	sn.resolve()
	if got := s.elemPerms(sn, &identity.Principal{UserID: 5}, 101, 3); got&View == 0 || got&Grant == 0 {
		t.Errorf("the manager above lost the element: %v", got.Strings())
	}
}

func TestParsePerms(t *testing.T) {
	if p, err := ParsePerms("view,edit"); err != nil || p != View|Edit {
		t.Fatal(p, err)
	}
	if p, _ := ParsePerms("all"); p != All {
		t.Fatal(p)
	}
	if _, err := ParsePerms("fly"); err == nil {
		t.Fatal("unknown permission accepted")
	}
}

// TestRebuildDuringChange: a rebuild that read the database before a
// change (and its invalidation) is not kept. Before 16.11.2026 it was
// stored, so a new category stayed invisible to its creator (404) and a
// revoked permission could stay in force until the next change.
func TestRebuildDuringChange(t *testing.T) {
	stale, fresh := snap(), snap()
	fresh.ancestors[5] = []int64{5} // the category created meanwhile
	s := &Service{}
	calls := 0
	s.builder = func(context.Context) (*snapshot, error) {
		calls++
		if calls == 1 {
			s.Invalidate() // the change commits while the first rebuild reads
			return stale, nil
		}
		return fresh, nil
	}
	got, err := s.load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != fresh || s.snap.Load() != fresh {
		t.Fatalf("the rebuild from before the change was kept (calls %d)", calls)
	}
	// later loads use the stored snapshot
	if got, _ := s.load(context.Background()); got != fresh || calls != 2 {
		t.Fatalf("calls %d", calls)
	}
}

// Viewers and Tokens decide in the search index what perms decides in the
// wiki: both must agree for every person and category.
func TestViewersMatchPerms(t *testing.T) {
	s := &Service{}
	sn := snap()
	sn.ancestors[5] = []int64{4, 5}
	sn.ancestors[6] = []int64{6}
	sn.class = map[int64]int{6: Internal}
	sn.rules[6] = []Rule{{ID: 6, CategoryID: 6, SubjectType: "guest", Permissions: View}}
	sn.rules[5] = []Rule{{ID: 5, CategoryID: 5, SubjectType: "authenticated", Permissions: Edit}} // no view bit
	sn.ancestors[7] = []int64{1, 2, 3, 7}
	sn.rules[7] = []Rule{{ID: 7, CategoryID: 7, SubjectType: "group", SubjectID: id(11), Permissions: View}}
	sn.resolve()
	people := []*identity.Principal{nil, {UserID: 5, Groups: []int64{10}}, {UserID: 9, Roles: []int64{7}}, {UserID: 9},
		{UserID: 3, Groups: []int64{11}, Roles: []int64{8}}}
	check := func() {
		t.Helper()
		for _, p := range people {
			tokens := map[string]bool{}
			for _, x := range Tokens(p) {
				tokens[x] = true
			}
			for cat := range sn.ancestors {
				match := false
				for _, v := range sn.viewers(cat) {
					match = match || tokens[v]
				}
				if want := s.perms(sn, p, cat)&View != 0; match != want {
					t.Errorf("person %+v, category %d: index says %v, wiki says %v (viewers %v)", p, cat, match, want, sn.viewers(cat))
				}
			}
		}
	}
	check()
	sn.deleted[2] = true
	check()
	if Tokens(&identity.Principal{UserID: 1, IsAdmin: true}) != nil {
		t.Error("administrators need no restriction")
	}
	if Tokens(&identity.Principal{UserID: 1, IsAdmin: true, Via: "apikey"}) == nil {
		t.Error("API keys of administrators are narrowed")
	}
}

func TestVisible(t *testing.T) {
	s := &Service{}
	sn := snap()
	s.snap.Store(sn)
	ids, all, err := s.Visible(context.Background(), &identity.Principal{UserID: 9, Roles: []int64{7}})
	// the guest rule on 1 applies to everybody; 2 and 3 have own rules
	if err != nil || all || len(ids) != 2 || ids[0] != 1 || ids[1] != 4 {
		t.Fatalf("visible: %v %v %v", ids, all, err)
	}
	if ids, all, _ = s.Visible(context.Background(), nil); all || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("guest: %v %v", ids, all)
	}
	if _, all, _ = s.Visible(context.Background(), &identity.Principal{UserID: 1, IsAdmin: true}); !all {
		t.Fatal("admin restricted")
	}
}
