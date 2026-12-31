package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// The guards that keep parallel title generation from misfiring: it must not
// rename a session that already has a title, nor make a model call without a
// user message or a provider.
func TestMaybeGenerateTitleGuards(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	runner := testRunner(ctx, t, db)

	// Already-titled session: no-op even with a user message (name guard runs
	// first, before touching a model).
	titled := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "Existing Title"}
	if err := sessions.Create(ctx, titled); err != nil {
		t.Fatalf("create titled session: %v", err)
	}
	runner.maybeGenerateTitle(ctx, titled, "gpt-test", "hello there", func(string, any) {})
	if got, _ := sessions.Get(ctx, titled.ID); got.Name != "Existing Title" {
		t.Errorf("titled session renamed to %q", got.Name)
	}

	// New Session but no user input: no model call, no rename.
	empty := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "New Session"}
	if err := sessions.Create(ctx, empty); err != nil {
		t.Fatalf("create empty session: %v", err)
	}
	runner.maybeGenerateTitle(ctx, empty, "gpt-test", "", func(string, any) {})
	if got, _ := sessions.Get(ctx, empty.ID); got.Name != "New Session" {
		t.Errorf("empty New Session renamed to %q", got.Name)
	}

	// New Session with input but no provider: still bails before any model call.
	noProv := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "New Session"}
	if err := sessions.Create(ctx, noProv); err != nil {
		t.Fatalf("create no-provider session: %v", err)
	}
	runner.maybeGenerateTitle(ctx, noProv, "", "a question", func(string, any) {})
	if got, _ := sessions.Get(ctx, noProv.ID); got.Name != "New Session" {
		t.Errorf("no-provider New Session renamed to %q", got.Name)
	}
}

func TestFallbackTitleClipsTheFirstLine(t *testing.T) {
	if got := fallbackTitle("  hello there  \nand a second line"); got != "hello there" {
		t.Fatalf("fallbackTitle = %q, want the first line", got)
	}
	long := strings.Repeat("字", store.AutoNameMax)
	if got := fallbackTitle("**" + long + "**more\nsecond line"); got != long {
		t.Fatalf("fallbackTitle(long) = %q, want %d runes without ellipsis", got, store.AutoNameMax)
	}
}

func TestPlainTitleStripsMarkdown(t *testing.T) {
	for in, want := range map[string]string{
		"**Fix build**":               "Fix build",
		"# Plan":                      "Plan",
		"### Release notes":           "Release notes",
		"`go test`":                   "go test",
		`"Quoted"`:                    "Quoted",
		"'Quoted'":                    "Quoted",
		"“Quoted”":                    "Quoted",
		"[docs](https://x)":           "docs",
		"> Summary of the thread":     "Summary of the thread",
		"- Fix the flaky test":        "Fix the flaky test",
		"1. Getting started":          "Getting started",
		"**\"Deploy plan\"**":         "Deploy plan",
		"***Bold and italic***":       "Bold and italic",
		"_Draft_":                     "Draft",
		"  Spread \n over\tlines  ":   "Spread over lines",
		"fix user_id and order_id":    "fix user id and order id",
		"rename *.go to *.txt":        "rename go to txt",
		"2 * 3 * 4":                   "2 3 4",
		"__init__.py":                 "init py",
		"_private_var_":               "private var",
		"*args and **kwargs":          "args and kwargs",
		"**Fix** the **build**":       "Fix the build",
		`"a" and "b"`:                 "a and b",
		"`a` and `b`":                 "a and b",
		"#123 is broken":              "123 is broken",
		"-5 degrees":                  "5 degrees",
		"[docs](https://x) and more":  "docs and more",
		"see [docs](https://x/a_(b))": "see docs",
		"C# and C++ basics":           "C Sharp and C Plus Plus basics",
		"🚀 **新版**：生成`公式`与~~流程图~~！":                    "新版 生成公式与流程图",
		"### 2) [生成图表](https://x) · v2.1 ✓":           "生成图表 v2 1",
		"```markdown\n**Fix** <b>tests</b>\n```":      "Fix tests",
		"Compare List<int> and List<string>":          "Compare List int and List string",
		"Explain x<y and a>b":                         "Explain x y and a b",
		`<strong class="note">Fix</strong><br/>build`: "Fix build",
		"cafe\u0301 • हिन्दी ↔ 한국어":                   "cafe\u0301 हिन्दी 한국어",
		"Go\u200bAPI\ufe0f ⚡️ 版本 2":                   "Go API 版本 2",
		"**":                                          "",
		`""`:                                          "",
		"🎊【】 · -- # ! ❤️":                             "",
		"[redacted]":                                  "",
	} {
		if got := plainTitle(in); got != want {
			t.Errorf("plainTitle(%q) = %q, want %q", in, got, want)
		}
		if !strings.ContainsAny(in, "\r\n") {
			if got := fallbackTitle(in + "\nsecond line"); got != want {
				t.Errorf("fallbackTitle(%q) = %q, want %q", in, got, want)
			}
		}
	}
}

func TestGeneratedTitleStoredAndBroadcast(t *testing.T) {
	for _, tc := range []struct{ response, want string }{
		{"### 🚀 **Fix** [build](https://x) #42!", "Fix build 42"},
		{"⚡️ ** 🎯", "Review changes"},
	} {
		ctx := t.Context()
		r, s, a := systemFixture(t, func(int, []byte) []any { return sayOutput(tc.response) })
		var event protocol.SessionTitleUpdated
		r.maybeGenerateTitle(ctx, s, a.ID, "**Review** changes!\nother text", func(kind string, data any) {
			if kind == protocol.EventSessionTitleUpdated {
				event = data.(protocol.SessionTitleUpdated)
			}
		})
		if got, err := r.Deps.Sessions.Get(ctx, s.ID); err != nil || got.Name != tc.want {
			t.Fatalf("saved session = %v, error = %v, want title %q", got, err, tc.want)
		}
		if event.SessionID != s.ID || event.Title != tc.want {
			t.Fatalf("event = %+v, want title %q for %s", event, tc.want, s.ID)
		}
	}
}
