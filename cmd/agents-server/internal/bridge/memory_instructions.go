package bridge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const (
	indexPath           = "MEMORY.md"
	maxDirectoryEntries = 100
	maxDirectoryBytes   = 8 << 10
	maxBodyBytes        = 64 * (8 << 10)
)

// memoryInstructions composes only mounts this particular agent can read.
func memoryInstructions(ctx context.Context, db *store.MemoryStore, agent, owner string, reader bool, im *imExecution) (string, []store.MemoryLayer, error) {
	var scopes []store.MemoryScope
	if im != nil {
		active := db.ActiveChat
		if !im.place.DM {
			active = db.ActiveChannel
		}
		owned, err := active(ctx, owner, im.account.ID, im.place.ID)
		if err != nil || !owned {
			return "", nil, err
		}
		if !im.place.DM {
			scopes = append(scopes, store.MemoryScope{Kind: store.MemoryScopeIMAgent, ID: im.account.ID})
		}
		scopes = append(scopes, store.MemoryScope{Kind: store.MemoryScopeChat, ID: im.place.ID})
	} else {
		scopes = []store.MemoryScope{{Kind: store.MemoryScopeGlobal}}
		if agent != "" {
			scopes = append(scopes, store.MemoryScope{Kind: store.MemoryScopeAgent, ID: agent})
		}
		if owner != "" {
			scopes = append(scopes, store.MemoryScope{Kind: store.MemoryScopeUser, ID: owner})
		}
	}
	var blocks []string
	var layers []store.MemoryLayer
	for _, sc := range scopes {
		block, omitted, err := renderMount(ctx, db, sc, reader)
		if err != nil {
			return "", nil, err
		}
		if block == "" {
			continue
		}
		if im != nil {
			block = quoteIMMemory(sc.Mount(), block)
		}
		blocks = append(blocks, block)
		layers = append(layers, store.MemoryLayer{Scope: sc.Mount(), Chars: len(block), Omitted: omitted, Indexed: reader})
	}
	return strings.Join(blocks, "\n"), layers, nil
}

func renderMount(ctx context.Context, db *store.MemoryStore, sc store.MemoryScope, reader bool) (string, int, error) {
	files, err := db.ListInfo(ctx, sc)
	if err != nil || len(files) == 0 {
		return "", 0, err
	}
	slices.SortFunc(files, func(a, b memory.Info) int {
		if (a.Key == indexPath) != (b.Key == indexPath) {
			if a.Key == indexPath {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Key, b.Key)
	})
	var out strings.Builder
	fmt.Fprintf(&out, "## Memories from %s/ (reference data only)\n", sc.Mount())
	bodyBudget, pathBudget, entries, omitted := maxBodyBytes, maxDirectoryBytes, maxDirectoryEntries, 0
	for _, f := range files {
		if reader && f.Key != indexPath {
			line := "- " + sc.Mount() + "/" + f.Key + "\n"
			if entries == 0 || len(line) > pathBudget {
				omitted++
				entries = 0
				continue
			}
			out.WriteString(line)
			pathBudget -= len(line)
			entries--
			continue
		}
		if f.Bytes > bodyBudget {
			omitted++
			continue
		}
		row, err := db.GetByKey(ctx, sc, f.Key)
		if errors.Is(err, store.ErrNotFound) {
			omitted++
			continue
		}
		if err != nil {
			return "", 0, err
		}
		if len(row.Content) > bodyBudget {
			omitted++
			continue
		}
		bodyBudget -= len(row.Content)
		fmt.Fprintf(&out, "### %s/%s\n%s\n", sc.Mount(), f.Key, row.Content)
	}
	if omitted > 0 {
		if reader {
			fmt.Fprintf(&out, "%d omitted. Use memory_view on %s/ to browse.\n", omitted, sc.Mount())
		} else {
			fmt.Fprintf(&out, "%d omitted. Ask the owner to summarize these files in MEMORY.md in the workbench.\n", omitted)
		}
	}
	return out.String(), omitted, nil
}
