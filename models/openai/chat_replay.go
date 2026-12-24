package openai

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4/option"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/reasoning"
)

// chatReplay belongs to one model call. openai-go resolves the endpoint
// from its options only when it constructs the HTTP request.
type chatReplay struct {
	providerID string
	marker     string
	thoughts   []chatThought
}

type chatThought struct {
	message      int
	marker, text string
}

func (r *chatReplay) options(settings *agents.ModelSettings) []option.RequestOption {
	return append(requestOptions(settings), option.WithMiddleware(r.bind))
}

// Neither the API key nor URL credentials and query parameters are identities.
func (r *chatReplay) bind(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	// The client may have its own model override in addition to ExtraBody.
	data, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, err
	}
	var model string
	if err := json.Unmarshal(body["model"], &model); err != nil || strings.TrimSpace(model) == "" {
		return nil, agents.NewUserError("chat_completions: request model must be a nonempty string")
	}
	u := req.URL
	identity, _ := json.Marshal([]string{r.providerID, u.Scheme, strings.ToLower(u.Host), u.EscapedPath(), model})
	digest := sha256.Sum256(identity)
	r.marker = reasoning.ChatPrefix + hex.EncodeToString(digest[:])
	var matched map[int]string
	for _, t := range r.thoughts {
		if t.marker == r.marker && t.text != "" {
			if matched == nil {
				matched = make(map[int]string)
			}
			matched[t.message] += t.text
		}
	}
	if len(matched) != 0 {
		if err := attachChatReasoning(body, matched); err != nil {
			return nil, fmt.Errorf("chat_completions: restoring reasoning: %w", err)
		}
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	// A retry must see the same body, including any restored reasoning.
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	req.Body, _ = req.GetBody()
	req.ContentLength = int64(len(data))
	return next(req)
}

// Preserve extra request fields and number precision when adding reasoning.
func attachChatReasoning(body map[string]json.RawMessage, matched map[int]string) error {
	var err error
	var messages []json.RawMessage
	if err := json.Unmarshal(body["messages"], &messages); err != nil {
		return err
	}
	for index, text := range matched {
		if index >= len(messages) {
			return fmt.Errorf("missing message at index %d", index)
		}
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(messages[index], &msg); err != nil {
			return err
		}
		if string(msg["role"]) != `"assistant"` {
			return fmt.Errorf("expected assistant at index %d", index)
		}
		msg["reasoning_content"], _ = json.Marshal(text)
		messages[index], err = json.Marshal(msg)
		if err != nil {
			return err
		}
	}
	body["messages"], err = json.Marshal(messages)
	return err
}
