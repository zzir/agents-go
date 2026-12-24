// Package history identifies Chat turns shared by compaction and the runner's history window.
package history

import (
	"bytes"
	"encoding/json"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/internal/reasoning"
)

type part struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	CallID string `json:"call_id"`
}

func readPart(e session.Entry) part {
	var p part
	_ = json.Unmarshal(e.Item, &p)
	return p
}

// ChatGroup returns the end of the assistant turn starting at start, including
// its tool results. A non-Chat entry has no group here.
func ChatGroup(entries []session.Entry, start int) (end int, calls bool) {
	if !bytes.Contains(entries[start].Item, []byte(reasoning.ChatItemPrefix)) {
		return start, false
	}
	var turn string
	pending := make(map[string]bool)
	end = start
	for i := start; i < len(entries); i++ {
		e := entries[i]
		if e.Kind != session.EntryKindItem {
			continue
		}
		p := readPart(e)
		if p.Type == "function_call_output" {
			if !pending[p.CallID] {
				break
			}
			delete(pending, p.CallID)
		} else {
			id := reasoning.ChatTurn(p.ID)
			if id == "" || (turn != "" && turn != id) {
				break
			}
			turn = id
			if p.Type == "function_call" {
				pending[p.CallID] = true
				calls = true
			}
		}
		end = i + 1
	}
	return end, calls
}

// ChatBoundary returns the group straddling a cut, or the cut itself.
// Calls can precede text or reasoning in a stream, so start at the first part.
func ChatBoundary(entries []session.Entry, cut int) (int, int) {
	start := cut
	var turn string
	for i := cut - 1; i >= 0; i-- {
		if entries[i].Kind != session.EntryKindItem {
			continue
		}
		p := readPart(entries[i])
		if p.Type == "function_call_output" && turn == "" {
			continue
		}
		id := reasoning.ChatTurn(p.ID)
		if id == "" || (turn != "" && turn != id) {
			break
		}
		turn, start = id, i
	}
	if start < cut {
		if end, _ := ChatGroup(entries, start); end > cut {
			return start, end
		}
	}
	return cut, cut
}
