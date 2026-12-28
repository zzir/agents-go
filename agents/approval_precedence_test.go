package agents

import "testing"

func approvalItem(tool, callID string) *ToolApprovalItem {
	return &ToolApprovalItem{ToolName: tool, CallID: callID}
}

func approvedCall(s *ApprovalStore, callID string) bool {
	d, ok := s.decisionFor(nil, "t", callID)
	return ok && d.approved
}

func rejectedCall(s *ApprovalStore, callID string) bool {
	d, ok := s.decisionFor(nil, "t", callID)
	return ok && !d.approved
}

// "Always approve" on one call and "reject" on another resolve the same way
// whichever was recorded first: the rejected call stays rejected.
func TestApprovalExactDecisionOutranksStandingInEitherOrder(t *testing.T) {
	standingFirst := NewApprovalStore()
	standingFirst.Approve(approvalItem("t", "c1"), true)
	standingFirst.Reject(approvalItem("t", "c2"), false, "no")

	exactFirst := NewApprovalStore()
	exactFirst.Reject(approvalItem("t", "c2"), false, "no")
	exactFirst.Approve(approvalItem("t", "c1"), true)

	for name, s := range map[string]*ApprovalStore{"standing first": standingFirst, "exact first": exactFirst} {
		if !approvedCall(s, "c1") || !rejectedCall(s, "c2") || !approvedCall(s, "c3") {
			t.Errorf("%s: c1 approved=%v, c2 rejected=%v, c3 approved=%v; want all true",
				name, approvedCall(s, "c1"), rejectedCall(s, "c2"), approvedCall(s, "c3"))
		}
	}
}

// An "always" decision made through a call replaces that call's own earlier
// decision: the person's last word on it stands.
func TestApprovalStandingDecisionReplacesItsOwnCallsEarlierOne(t *testing.T) {
	s := NewApprovalStore()
	s.Approve(approvalItem("t", "c2"), false)
	s.Reject(approvalItem("t", "c2"), true, "never")
	if !rejectedCall(s, "c2") {
		t.Error("approve once, then always reject, on the same call: want rejected")
	}

	s = NewApprovalStore()
	s.Reject(approvalItem("t", "c2"), false, "no")
	s.Approve(approvalItem("t", "c2"), true)
	if !approvedCall(s, "c2") {
		t.Error("reject once, then always approve, on the same call: want approved")
	}
}

func TestNestedApprovalSharesOnlyStandingDecisions(t *testing.T) {
	parent, child := NewApprovalStore(), NewApprovalStore()
	parent.Approve(approvalItem("t", "c1"), true)
	parent.Reject(approvalItem("t", "c2"), false, "parent only")
	child.Reject(approvalItem("t", "c3"), false, "child only")
	parent.shareStanding(child, []*ToolApprovalItem{approvalItem("t", "c2"), approvalItem("t", "c3")})
	if !approvedCall(child, "c2") || !approvedCall(child, "c9") || !rejectedCall(child, "c3") {
		t.Fatal("child must keep its exact decision and inherit only the standing grant")
	}
	if d, ok := parent.decisionFor(nil, "t", "c2"); !ok || d.approved || d.message != "parent only" {
		t.Fatal("parent lost its exact rejection")
	}
}

func TestStandingApprovalFollowsAgentKey(t *testing.T) {
	a, b := &Agent{Name: "same"}, &Agent{Name: "same"}
	s := &RunState{CurrentAgent: a, Approvals: NewApprovalStore()}
	s.Approve(&ToolApprovalItem{Agent: a, ToolName: "run", CallID: "one"}, true)
	data, err := s.MarshalJSONWithAgentKeys(map[*Agent]string{a: "a", b: "b"})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RunStateFromJSON(data, map[string]*Agent{"a": a, "b": b})
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range []*ApprovalStore{s.Approvals, restored.Approvals} {
		if d, ok := store.decisionFor(a, "run", "two"); !ok || !d.approved {
			t.Fatal("lost owner's approval")
		}
		if _, ok := store.decisionFor(b, "run", "two"); ok {
			t.Fatal("other agent inherited approval")
		}
	}
}
