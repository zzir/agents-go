package store_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Measure the storage read and response encoding. Setup and HTTP transport
// are excluded. The wire metric is the uncompressed JSON size.
func BenchmarkLongSession(b *testing.B) {
	db := testdb.New(b)
	ctx := b.Context()
	sessions := store.NewSessionStore(db)
	chat := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Name: "long"}
	if err := sessions.Create(ctx, chat); err != nil {
		b.Fatal(err)
	}
	entries := store.NewEntryStoreFor(db, chat.Ref())
	traces := store.NewTraceStore(db)
	text := strings.Repeat("x", 256)
	turn := []session.Entry{
		{Item: json.RawMessage(`{"role":"user","content":"prompt"}`), Source: agents.Source{Type: agents.SourceUser}},
		{Item: json.RawMessage(`{"role":"assistant","content":"` + text + `"}`), Source: agents.Source{Type: agents.SourceModel}},
	}
	var after string
	for i := range 5000 {
		if i == 4999 {
			page, err := sessions.MessagePage(ctx, chat, "", "", 100)
			if err != nil {
				b.Fatal(err)
			}
			after = page.After
		}
		entries.SetRunID(store.NewID())
		if err := entries.Append(ctx, turn...); err != nil {
			b.Fatal(err)
		}
	}
	var run string
	for i := range 10000 {
		if i%20 == 0 {
			run = store.NewID()
		}
		row := store.TraceEvent{SessionID: chat.ID, RunID: run, Kind: "span", SpanID: fmt.Sprintf("span-%d", i), Name: "generation", Detail: "gpt-test", StartedAt: "2026-12-01T00:00:00Z", EndedAt: "2026-12-01T00:00:01Z",
			Data: fmt.Sprintf(`{"input_tokens":1000,"output_tokens":100,"model":"gpt-test","input":[{"role":"user","content":"prompt %d %s"}]}`, i, text)}
		if err := traces.Insert(ctx, &row); err != nil {
			b.Fatal(err)
		}
	}
	bench := func(name string, read func() (any, error)) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var size, messages int
			for b.Loop() {
				rows, err := read()
				if err != nil {
					b.Fatal(err)
				}
				data, err := json.Marshal(rows)
				if err != nil {
					b.Fatal(err)
				}
				size = len(data)
				if page, ok := rows.(store.MessagePage); ok {
					messages = len(page.Entries)
				}
			}
			b.ReportMetric(float64(size), "json-B/op")
			if messages > 0 {
				b.ReportMetric(float64(messages), "messages/op")
			}
		})
	}
	bench("messages/all", func() (any, error) { return entries.GetEntries(ctx) })
	bench("messages/latest100", func() (any, error) { return sessions.MessagePage(ctx, chat, "", "", 100) })
	bench("messages/append2", func() (any, error) { return sessions.MessagePage(ctx, chat, "", after, 100) })
	page, err := sessions.MessagePage(ctx, chat, "", "", 100)
	if err != nil {
		b.Fatal(err)
	}
	update, err := session.NewUpdateEntry(page.Entries[0].EntryID, agents.ItemDisplay{Text: "updated"})
	if err != nil {
		b.Fatal(err)
	}
	if err := entries.Append(ctx, update); err != nil {
		b.Fatal(err)
	}
	bench("messages/latest100Updated", func() (any, error) { return sessions.MessagePage(ctx, chat, "", "", 100) })
	bench("traces/summary/runs21", func() (any, error) { return traces.ListSummaryByRun(ctx, chat.ID, "", 21) })
	for _, limit := range []int{0, 100} {
		bench(fmt.Sprintf("traces/summary/limit%d", limit), func() (any, error) { return traces.ListSummaryBySession(ctx, chat.ID, "", limit) })
		bench(fmt.Sprintf("traces/full/limit%d", limit), func() (any, error) { return traces.ListBySession(ctx, chat.ID, "", limit) })
	}
}
