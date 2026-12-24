# Skills

The SDK's `skills` package implements the `SKILL.md` document format of the open
[Agent Skills](https://github.com/agentskills/agentskills) spec. A skill is one
Markdown document with YAML frontmatter carrying its `name` and `description`.

Skills map onto plain SDK primitives — no sandbox required — following the format's progressive disclosure, with storage owned by the caller:

| Stage | Agent Skills | This package |
|---|---|---|
| Discovery | load name + description | `Parse` per document, `RenderIndex` → agent instructions |
| Activation / execution | read the full document | a `read_skill` function tool you provide (return content by name) |

## Usage

```go
import "github.com/zzir/agents-go/skills"

data, _ := os.ReadFile("skills/pdf/SKILL.md")
sk, err := skills.Parse(data) // validate frontmatter; sk.Name, sk.Description
content := map[string]string{sk.Name: string(data)}

readSkill := agents.NewTool("read_skill",
    "Read a skill's full SKILL.md instructions by name.",
    func(_ context.Context, _ *agents.ToolContext, args struct {
        Name string `json:"name"`
    }) (string, error) {
        doc, ok := content[args.Name]
        if !ok {
            return "", fmt.Errorf("no skill named %q", args.Name)
        }
        return doc, nil
    })

agent := &agents.Agent{
    Name: "assistant",
    Instructions: func(ctx context.Context, rc *agents.RunContext, a *agents.Agent) (string, error) {
        return base + "\n" + skills.RenderIndex([]skills.Skill{sk}), nil // discovery
    },
    Tools: []*agents.Tool{readSkill}, // activation
}
```

- **`Parse(data)`** validates one SKILL.md document. The name must have
  1–64 lowercase ASCII letters or digits, with optional single hyphens
  between groups. The length limit includes hyphens. A description is
  required and may contain up to 1,024 characters. Other keys are ignored.
- **`RenderIndex(skills)`** builds the discovery section (each skill's name and description, plus how-to-use guidance) to add to an agent's instructions. The skill body is **not** inlined — progressive disclosure keeps the context footprint small. The rendered text names a `read_skill` tool, so pair it with a function tool of that name that takes a skill name and returns the document.

The caller chooses where the documents live and handles storage. The agents-server workbench, for example, stores skills as rows and serves `read_skill` from its database.

Run the [example](../../skills/example/main.go) with `(cd skills && go run ./example)` so it finds the bundled documents.
