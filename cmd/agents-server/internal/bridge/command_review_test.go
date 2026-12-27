package bridge

import (
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestAutomaticCommandSurface(t *testing.T) {
	for _, args := range []string{`{"cmd":"pwd; echo x"}`, `{"cmd":"pwd","session_id":"p"}`, `{"cmd":"pwd","background":true}`, `{"cmd":"pwd","workdir":"other"}`, `{"cmd":"pwd","timeout_seconds":99}`, `{"cmd":"pwd","extra":true}`} {
		if sandboxes.AutomaticRead(args) {
			t.Errorf("allowed %s", args)
		}
	}
	for _, mode := range []string{"never", "always", "on_change"} {
		a := &store.AgentConfig{Name: "a", Model: "m", Approval: store.ApprovalGroup{Mode: mode, CommandReview: "auto", ApproveTools: store.StringList{"exec_command"}}}
		if _, err := DecodeAgentSpec(a); err == nil {
			t.Fatalf("accepted incompatible %s", mode)
		}
	}
}

func TestCommandReviewer(t *testing.T) {
	for _, tc := range []struct {
		mode, cmd, verdict, want string
		direct                   bool
	}{
		{"assist", "pwd", "allow", "allow", true},
		{"auto", "pwd", "ask", "ask", true},
		{"auto", "pwd", "allow", "", true},
		{"auto", "echo data", "allow", "allow", true},
		{"auto", "pwd", "block", "block", true},
		{"auto", "pwd", "invalid", "unavailable", true},
		{"auto", "pwd", "conflicting", "unavailable", true},
		{"auto", "pwd", "internal", "skip", false},
	} {
		t.Run(tc.mode+"-"+tc.verdict+"-"+tc.cmd, func(t *testing.T) {
			ctx := t.Context()
			srv := execSeriesModel(t, tc.cmd)
			defer srv.Close()
			r, s, a := trustFixture(t, srv.URL)
			a.Approval.CommandReview = tc.mode
			if _, err := r.db.NewUpdate().Model(a).Column("approval").WherePK().Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
				t.Fatal(err)
			}
			review := systemModel(t, func(_ int, b []byte) []any {
				checkSystemBudget(t, b, 384)
				if !tc.direct || !strings.Contains(string(b), tc.cmd) {
					t.Error("unexpected review input")
				}
				if tc.verdict == "conflicting" {
					return append(sayOutput(`{"decision":"allow"}`), sayOutput(`{"decision":"block"}`)...)
				}
				return sayOutput(`{"decision":"` + tc.verdict + `"}`)
			})

			helper := &store.AgentConfig{Name: "command reviewer", Model: "gpt-test", OwnerID: s.OwnerID, Scope: store.ScopeGlobal, ProviderID: testProvider(t, r.db, "review", "k", review.URL)}
			if err := r.Deps.AgentConfigs.Create(ctx, helper); err != nil {
				t.Fatal(err)
			}
			if err := r.Deps.Settings.Set(ctx, settings.KeyCommandAgent, helper.ID); err != nil {
				t.Fatal(err)
			}
			id, err := r.StartRun(s.ID, a.ID, s.WorkspaceID, RunInput{Direct: tc.direct, Text: "show the working directory"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if status := awaitRunSettled(t, r, id); status != RunCompleted {
					t.Fatalf("auto: %s", status)
				}
				id, err = r.StartRun(s.ID, a.ID, s.WorkspaceID, TextInput("again"), nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				pausedCommand(t, r, s.ID, id)
				return
			}
			call := pausedCommand(t, r, s.ID, id)
			if (tc.want == "skip" && call.CommandReview != "") || (tc.want != "skip" && call.CommandReview != tc.want) {
				t.Fatalf("advice %q, want %q", call.CommandReview, tc.want)
			}
		})
	}
}

func TestCommandReviewPreservesLateInput(t *testing.T) {
	for _, action := range []string{"steer", "consumed", "stop", "pending"} {
		t.Run(action, func(t *testing.T) {
			h := NewRunHub(t.Context())
			if _, _, err := h.register("r", "s", "", "", "", nil); err != nil {
				t.Fatal(err)
			}
			ctrl := &agents.RunControl{}
			h.setControl("r", ctrl)
			switch action {
			case "steer":
				if ok, err := h.Inject("r", protocol.InjectQueueSteer, "wait"); !ok || err != nil {
					t.Fatalf("inject: %v, %v", ok, err)
				}
			case "consumed":
				h.nextInjection("r")
			case "stop":
				h.StopAfterTurn("r")
			}
			state := &agents.RunState{}
			if action == "pending" {
				state.PendingInput.Steer = agents.InputItemsFromText("wait")
			}
			if h.finishCommandReview("r", ctrl, state) {
				t.Error("accepted a review of an outdated request")
			}
			if (action == "steer" || action == "pending") && len(state.PendingInput.Steer) != 1 {
				t.Error("steer missing from paused state")
			}
			if ok, _ := h.Inject("r", protocol.InjectQueueSteer, "late"); ok {
				t.Error("input accepted after snapshot")
			}
		})
	}
}
