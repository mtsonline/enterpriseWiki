package keys

import "testing"

// TestPolicyWeaker: what asks less than before is weaker – fewer
// approvals, a shorter wait, a longer validity, a weaker signature, more
// people who may approve, a lower or dropped minimum of a group.
func TestPolicyWeaker(t *testing.T) {
	base := Policy{Approvals: 2, WaitHours: 24, ValidHours: 72, Require: "signature.passkey",
		Approvers: Approvers{Users: []int64{1}, Groups: []GroupMin{{ID: 10, Min: 1}, {ID: 11, Min: 1}}, Roles: []int64{5}}}
	with := func(f func(p *Policy)) Policy {
		p := base
		p.Approvers = Approvers{Users: append([]int64{}, base.Approvers.Users...), Groups: append([]GroupMin{}, base.Approvers.Groups...), Roles: append([]int64{}, base.Approvers.Roles...)}
		f(&p)
		return p
	}
	for name, c := range map[string]struct {
		p    Policy
		weak bool
	}{
		"same":                {base, false},
		"fewer approvals":     {with(func(p *Policy) { p.Approvals = 1 }), true},
		"more approvals":      {with(func(p *Policy) { p.Approvals = 3 }), false},
		"shorter wait":        {with(func(p *Policy) { p.WaitHours = 1 }), true},
		"longer validity":     {with(func(p *Policy) { p.ValidHours = 100 }), true},
		"any advanced method": {with(func(p *Policy) { p.Require = "advanced" }), true},
		"another method":      {with(func(p *Policy) { p.Require = "signature.other" }), true},
		"qualified":           {with(func(p *Policy) { p.Require = "qualified" }), false},
		"everybody":           {with(func(p *Policy) { p.Approvers = Approvers{} }), true},
		"one more person":     {with(func(p *Policy) { p.Approvers.Users = append(p.Approvers.Users, 2) }), true},
		"one more role":       {with(func(p *Policy) { p.Approvers.Roles = append(p.Approvers.Roles, 6) }), true},
		"one more group":      {with(func(p *Policy) { p.Approvers.Groups = append(p.Approvers.Groups, GroupMin{ID: 12}) }), true},
		"lower minimum":       {with(func(p *Policy) { p.Approvers.Groups[1].Min = 0 }), true},
		"dropped minimum":     {with(func(p *Policy) { p.Approvers.Groups = p.Approvers.Groups[:1] }), true},
		"higher minimum":      {with(func(p *Policy) { p.Approvers.Groups[1].Min = 2 }), false},
		"one person less":     {with(func(p *Policy) { p.Approvers.Users = nil }), false},
	} {
		if got := c.p.Weaker(base); got != c.weak {
			t.Errorf("%s: weaker %v, want %v", name, got, c.weak)
		}
	}
	// from everybody, a list is never weaker
	open := base
	open.Approvers = Approvers{}
	if base.Weaker(open) {
		t.Error("a list of approvers instead of everybody counts as weaker")
	}
}

// TestApproversValidate: lists without duplicates or bad ids, minimums
// that the approvals can meet.
func TestApproversValidate(t *testing.T) {
	for name, c := range map[string]struct {
		a         Approvers
		approvals int
		ok        bool
	}{
		"empty":             {Approvers{}, 0, true},
		"two groups of one": {Approvers{Groups: []GroupMin{{ID: 1, Min: 1}, {ID: 2, Min: 1}}}, 2, true},
		"minimums too many": {Approvers{Groups: []GroupMin{{ID: 1, Min: 1}, {ID: 2, Min: 1}}}, 1, false},
		"duplicate user":    {Approvers{Users: []int64{3, 3}}, 1, false},
		"bad id":            {Approvers{Roles: []int64{0}}, 1, false},
		"negative minimum":  {Approvers{Groups: []GroupMin{{ID: 1, Min: -1}}}, 1, false},
		"duplicate group":   {Approvers{Groups: []GroupMin{{ID: 1}, {ID: 1}}}, 1, false},
	} {
		if err := c.a.validate(c.approvals, 50); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestChainWeaker: a fixed order is stronger only when it keeps every step
// in its place and adds steps at the end; another mode is never stronger.
func TestChainWeaker(t *testing.T) {
	a, b, c := Approvers{Users: []int64{1}}, Approvers{Groups: []GroupMin{{ID: 2}}}, Approvers{Roles: []int64{3}}
	chain := func(steps ...Approvers) Policy {
		return Policy{Mode: ModeChain, Chain: steps, WaitHours: 0, ValidHours: 72, Require: "advanced"}
	}
	old := chain(a, b)
	for name, c := range map[string]struct {
		p    Policy
		weak bool
	}{
		"same":                 {chain(a, b), false},
		"a step at the end":    {chain(a, b, c), false},
		"a step less":          {chain(a), true},
		"another order":        {chain(b, a), true},
		"a step in between":    {chain(a, c, b), true},
		"another step":         {chain(a, c), true},
		"any of the approvers": {Policy{Mode: ModeKOfN, Approvals: 5, ValidHours: 72, Require: "advanced"}, true},
	} {
		if got := c.p.Weaker(old); got != c.weak {
			t.Errorf("%s: weaker %v, want %v", name, got, c.weak)
		}
	}
	if !chain(a).Weaker(Policy{Approvals: 1, ValidHours: 72, Require: "advanced"}) {
		t.Error("a fixed order instead of any approvers counts as stronger")
	}
	if err := chain().Validate(DefaultBounds); err == nil {
		t.Error("a fixed order without steps")
	}
	if err := chain(a, Approvers{}).Validate(DefaultBounds); err == nil {
		t.Error("a step without approvers")
	}
	if err := chain(Approvers{Groups: []GroupMin{{ID: 2, Min: 1}}}).Validate(DefaultBounds); err == nil {
		t.Error("a minimum in a step")
	}
	if n := chain(a, b, c).normalized(); n.Approvals != 3 || !n.Approvers.Empty() {
		t.Errorf("normalized: %+v", n)
	}
}
