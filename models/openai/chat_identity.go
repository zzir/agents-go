package openai

import (
	"crypto/rand"
	"strings"

	"github.com/zzir/agents-go/internal/reasoning"
)

// A completion ID belongs to the upstream trace. A local turn must remain
// distinct even when the gateway omits or reuses that ID.
func newChatTurn(marker string) *chatTurn {
	return &chatTurn{id: rand.Text(), replayMarker: marker}
}

const chatCallPrefix = "agents_call_"

// An earlier use of this wire ID may be outside the visible history.
func (t *chatTurn) localCallID(wire string) string {
	if wire == "" {
		return ""
	}
	return chatCallPrefix + t.id + "_" + wire
}

// Only the matching turn can decode a local alias. Other adapters may
// supply IDs that happen to begin with the same prefix.
func chatWireCallID(itemID, local string) string {
	turn, ok := strings.CutPrefix(reasoning.ChatTurn(itemID), chatItemPrefix)
	if !ok {
		return local
	}
	return strings.TrimPrefix(local, chatCallPrefix+turn+"_")
}
