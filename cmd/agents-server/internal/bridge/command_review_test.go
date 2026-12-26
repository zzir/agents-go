package bridge

import (
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestAutomaticCommandSurface(t *testing.T) {
	for _, args := range []string{`{"cmd":"pwd; echo x"}`, `{"cmd":"pwd","session_id":"p"}`, `{"cmd":"pwd","background":true}`, `{"cmd":"pwd","workdir":"other"}`, `{"cmd":"pwd","timeout_seconds":99}`, `{"cmd":"pwd","extra":true}`} {
		if safeRead(args) {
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
				checkShortTaskBudget(t, b)
				if !tc.direct || !strings.Contains(string(b), tc.cmd) {
					t.Error("unexpected review input")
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
