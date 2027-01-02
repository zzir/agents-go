package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSandboxReview(t *testing.T) {
	ctx := t.Context()
	s, b, _ := fixture(t, everyGrant())
	preview := func(raw string) *Review {
		t.Helper()
		rev, err := s.Preview(ctx, b, "sandboxes", "configure_sandbox", raw)
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	e := preview(`{"operation":"create","config":{"name":"remote","type":"e2b","e2b":{"template_id":"workbench","auto_pause":true}}}`)
	if e.Preview.Credential == "" {
		t.Fatal("missing request for credential")
	}
	e.Credential = "sentinel-secret"
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), e.Credential) {
		t.Fatal("credential persisted in approval")
	}
	got, err := s.Commit(ctx, b, approve(t, s, b, e), "call", e)
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.Query(ctx, b, "workbench_get", fmt.Sprintf(`{"resource":"sandboxes","id":"%s"}`, got.ID))
	if err != nil || strings.Contains(view, e.Credential) {
		t.Fatal("sandbox query", err)
	}
	sb := apply(t, s, b, "configure_sandbox", `{"operation":"create","config":{"name":"local","type":"docker","docker":{"image":"alpine","memory_mb":128}}}`)
	change := func(fields string) *Review {
		t.Helper()
		return preview(fmt.Sprintf(`{"operation":"update","id":"%s","changes":%s}`, sb, fields))
	}
	stale := change(`{"docker":{"image":"alpine:3"}}`)
	ws := &store.Workspace{OwnerID: b.Owner, SandboxID: sb, Name: "workspace"}
	if err := store.NewWorkspaceStore(s.DB).Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, approve(t, s, b, stale), "call", stale); err == nil {
		t.Fatal("new workspace did not invalidate preview")
	}
	if _, err := s.Preview(ctx, b, "sandboxes", "configure_sandbox", fmt.Sprintf(`{"operation":"delete","id":"%s"}`, sb)); err == nil {
		t.Fatal("removed a bound sandbox")
	}
	prompt := change(`{"prompt":"Use the shared tools"}`)
	if _, err := s.Commit(ctx, b, approve(t, s, b, prompt), "call", prompt); err != nil {
		t.Fatal(err)
	}
	cur, err := store.NewWorkspaceStore(s.DB).Get(ctx, ws.ID)
	if err != nil || cur.RuntimeGen != ws.RuntimeGen {
		t.Fatal("retired on prompt edit", err)
	}
	workspaceChanged := change(`{"docker":{"image":"alpine:3"}}`)
	cur.Name = "different"
	if _, err := store.NewWorkspaceStore(s.DB).Update(ctx, cur.ID, cur, cur.Revision, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, approve(t, s, b, workspaceChanged), "call", workspaceChanged); err == nil {
		t.Fatal("missed a changed workspace revision")
	}
	update := change(`{"docker":{"image":"alpine:3"}}`)
	attempts := 0
	s.Sync = func(context.Context, string, string) error {
		attempts++
		if attempts == 1 {
			return errors.New("runtime unavailable")
		}
		return nil
	}
	res, err := s.Commit(ctx, b, approve(t, s, b, update), "call", update)
	if err != nil || attempts != 1 || !strings.Contains(res.Outcome, "pending") {
		t.Fatal(res, err, attempts)
	}
	if err := s.Recover(ctx); err != nil || attempts != 2 {
		t.Fatal("sync not recovered", err)
	}
	cur, err = store.NewWorkspaceStore(s.DB).Get(ctx, ws.ID)
	if err != nil || cur.RuntimeGen != ws.RuntimeGen+1 {
		t.Fatal("runtime change repeated", err)
	}
}
