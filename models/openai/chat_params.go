package openai

import (
	"slices"
	"strings"

	oai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/reasoning"
	"github.com/zzir/agents-go/models/modelkit"
)

// ChatCompletionsProvider resolves model names on a Chat Completions endpoint.
type ChatCompletionsProvider struct {
	client       oai.ChatCompletionService
	providerID   string
	defaultModel string
}

// NewChatCompletionsProvider uses the same client options and retry policy as
// NewProvider. The base URL is the API root, without /chat/completions.
func NewChatCompletionsProvider(opts ...option.RequestOption) *ChatCompletionsProvider {
	return &ChatCompletionsProvider{client: newClient(opts...).Chat.Completions}
}

// WithProviderID separates accounts or deployments that use the same endpoint.
// Use a stable non-secret ID before resolving models. The endpoint and effective
// model name always participate in reasoning replay, even when id is empty.
func (p *ChatCompletionsProvider) WithProviderID(id string) *ChatCompletionsProvider {
	p.providerID = id
	return p
}

// WithDefaultModel sets the model for agents that omit a model name.
func (p *ChatCompletionsProvider) WithDefaultModel(name string) *ChatCompletionsProvider {
	p.defaultModel = name
	return p
}

// Model implements agents.ModelProvider.
func (p *ChatCompletionsProvider) Model(name string) (agents.Model, error) {
	if name == "" {
		name = p.defaultModel
	}
	if name == "" {
		return nil, agents.NewUserError("chat_completions: no model specified — set Agent.Model or WithDefaultModel")
	}
	return &ChatCompletionsModel{model: name, client: p.client, providerID: p.providerID}, nil
}

// ChatCompletionsModel translates canonical Responses items at the model boundary.
type ChatCompletionsModel struct {
	client     oai.ChatCompletionService
	model      string
	providerID string
}

var chatUnsupported = []modelkit.Feature{
	modelkit.FeaturePreviousResponseID, modelkit.FeatureConversationID,
	modelkit.FeatureTruncation, modelkit.FeatureContextManagement,
	modelkit.FeatureReasoningSummary, modelkit.FeatureResponseInclude,
}

// ChatCompletionsCapabilities lists the request features this adapter rejects.
// Individual gateways may impose additional restrictions.
func ChatCompletionsCapabilities() modelkit.Capabilities {
	return modelkit.Capabilities{Unsupported: slices.Clone(chatUnsupported)}
}

func (m *ChatCompletionsModel) buildParams(req agents.ModelRequest, replay *chatReplay) (oai.ChatCompletionNewParams, error) {
	var p oai.ChatCompletionNewParams
	if err := modelkit.Reject("chat_completions", req, chatUnsupported...); err != nil {
		return p, err
	}
	s := modelkit.Settings(req.Settings)
	model := m.model
	if extra, ok := s.ExtraBody["model"]; ok {
		name, valid := extra.(string)
		if !valid || strings.TrimSpace(name) == "" {
			return p, agents.NewUserError("chat_completions: extra_body.model must be a nonempty string")
		}
		model = name
	}
	replay.providerID = m.providerID
	messages, err := chatMessages(req, replay)
	if err != nil {
		return p, err
	}
	p.Model, p.Messages = model, messages
	if _, replaced := s.ExtraBody["messages"]; replaced {
		replay.thoughts = nil
	}
	for _, tool := range convertTools(req.Tools, req.Handoffs) {
		f := tool.OfFunction
		p.Tools = append(p.Tools, oai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name: f.Name, Description: f.Description, Parameters: f.Parameters, Strict: f.Strict,
		}))
	}
	if schema := req.OutputSchema; schema != nil {
		p.ResponseFormat.OfJSONSchema = &shared.ResponseFormatJSONSchemaParam{
			JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
				Name: schema.Name(), Schema: schema.JSONSchema(), Strict: oai.Bool(schema.IsStrictJSONSchema()),
			},
		}
	}
	switch s.ToolChoice {
	case "":
	case agents.ToolChoiceAuto, agents.ToolChoiceRequired, agents.ToolChoiceNone:
		p.ToolChoice.OfAuto = oai.String(string(s.ToolChoice))
	default:
		p.ToolChoice = oai.ToolChoiceOptionFunctionToolChoice(oai.ChatCompletionNamedToolChoiceFunctionParam{Name: string(s.ToolChoice)})
	}
	if s.ParallelToolCalls != nil && (!*s.ParallelToolCalls || len(p.Tools) > 0) {
		p.ParallelToolCalls = oai.Bool(*s.ParallelToolCalls)
	}
	if s.Temperature != nil {
		p.Temperature = oai.Float(*s.Temperature)
	}
	if s.TopP != nil {
		p.TopP = oai.Float(*s.TopP)
	}
	if s.MaxTokens != nil {
		if _, ok := s.ExtraBody["max_completion_tokens"]; ok {
			return p, agents.NewUserError("chat_completions: use either MaxTokens or max_completion_tokens")
		}
		p.MaxTokens = oai.Int(*s.MaxTokens)
	}
	if s.TopLogprobs != nil {
		p.Logprobs = oai.Bool(true)
		p.TopLogprobs = oai.Int(*s.TopLogprobs)
	}
	if s.Store != nil {
		p.Store = oai.Bool(*s.Store)
	}
	if s.Reasoning != nil {
		p.ReasoningEffort = shared.ReasoningEffort(s.Reasoning.Effort)
	}
	if s.PromptCacheKey != "" {
		p.PromptCacheKey = oai.String(s.PromptCacheKey)
	}
	if c := s.PromptCacheOptions; c != nil {
		p.PromptCacheOptions = oai.ChatCompletionNewParamsPromptCacheOptions{Mode: string(c.Mode), Ttl: c.TTL}
	}
	p.PromptCacheRetention = oai.ChatCompletionNewParamsPromptCacheRetention(s.PromptCacheRetention)
	p.Metadata = s.Metadata
	p.ServiceTier = oai.ChatCompletionNewParamsServiceTier(s.ServiceTier)
	p.Verbosity = oai.ChatCompletionNewParamsVerbosity(s.Verbosity)
	return p, nil
}

// Chat groups a turn's reasoning, text and parallel calls into one assistant message.
func chatMessages(req agents.ModelRequest, replay *chatReplay) ([]oai.ChatCompletionMessageParamUnion, error) {
	items, err := modelkit.ParseInput(req.Input)
	if err != nil {
		return nil, err
	}
	// ReasoningItemIDOmit clears only reasoning IDs. Recover their turn
	// from the adjacent Chat output without changing the caller's history.
	for i, item := range items {
		if item.Type != "reasoning" || item.ID != "" || !strings.HasPrefix(item.EncryptedContent, reasoning.ChatPrefix) {
			continue
		}
		if i+1 < len(items) && reasoning.ChatTurn(items[i+1].ID) != "" && !strings.HasSuffix(items[i+1].ID, "_0") {
			items[i].ID = items[i+1].ID
		} else if i > 0 {
			items[i].ID = items[i-1].ID
		}
	}
	out := make([]oai.ChatCompletionMessageParamUnion, 0, len(items)+1)
	if req.SystemInstructions != "" {
		out = append(out, oai.SystemMessage(req.SystemInstructions))
	}
	for len(items) > 0 {
		if !chatAssistantItem(items[0]) {
			msg, err := chatInputMessage(items[0])
			if err != nil {
				return nil, err
			}
			// A cropped history can begin with an orphan output.
			if items[0].Type != "function_call_output" {
				out = append(out, msg)
			}
			items = items[1:]
			continue
		}

		// Responses can interleave messages and calls before any results.
		// Chat requires each assistant's results immediately after its calls.
		n := 0
		for n < len(items) && chatAssistantItem(items[n]) {
			n++
		}
		parts := items[:n]
		items = items[n:]
		results := make(map[string]string)
		for len(items) > 0 && items[0].Type == "function_call_output" {
			item := items[0]
			text, err := chatText(item, item.Output)
			if err != nil {
				return nil, err
			}
			if _, exists := results[item.CallID]; !exists {
				results[item.CallID] = text
			}
			items = items[1:]
		}
		for len(parts) > 0 {
			msg, count, err := chatAssistant(parts)
			if err != nil {
				return nil, err
			}
			group := parts[:count]
			parts = parts[count:]
			if msg == nil {
				continue
			}
			index := len(out)
			out = append(out, oai.ChatCompletionMessageParamUnion{OfAssistant: msg})
			for _, part := range group {
				switch part.Type {
				case "reasoning":
					if strings.HasPrefix(part.EncryptedContent, reasoning.ChatPrefix) {
						replay.thoughts = append(replay.thoughts, chatThought{index, part.EncryptedContent, strings.Join(part.ContentTexts, "")})
					}
				case "function_call":
					if result, ok := results[part.CallID]; ok {
						out = append(out, oai.ToolMessage(result, chatWireCallID(part.ID, part.CallID)))
						delete(results, part.CallID)
					}
				}
			}
		}
	}
	return out, nil
}

func chatAssistantItem(item modelkit.Item) bool {
	return item.Type == "reasoning" || item.Type == "function_call" || (item.Type == "message" && item.Role == "assistant")
}

// Chat parts can start in any order. An assistant summary or another
// response must never absorb the following turn's reasoning or tools.
func chatAssistant(items []modelkit.Item) (*oai.ChatCompletionAssistantMessageParam, int, error) {
	msg := &oai.ChatCompletionAssistantMessageParam{}
	var text, refusal strings.Builder
	var hasMessage bool
	n := 0
	turn := reasoning.ChatTurn(items[0].ID)
	for _, item := range items {
		if !chatAssistantItem(item) || (item.Type == "message" && hasMessage) {
			break
		}
		if n > 0 && reasoning.ChatTurn(item.ID) != turn {
			break
		}
		n++
		switch item.Type {
		case "function_call":
			msg.ToolCalls = append(msg.ToolCalls, oai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &oai.ChatCompletionMessageFunctionToolCallParam{
					ID: chatWireCallID(item.ID, item.CallID), Function: oai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name: item.Name, Arguments: item.Arguments,
					},
				},
			})
		case "message":
			hasMessage = true
			for _, part := range item.Parts {
				switch {
				case part.IsText():
					text.WriteString(part.Text)
				case part.Type == "refusal":
					refusal.WriteString(part.Refusal)
				default:
					return nil, 0, agents.NewUserError("chat_completions: unsupported assistant part %q", part.Type)
				}
			}
		}
	}
	if !hasMessage && len(msg.ToolCalls) == 0 {
		return nil, n, nil
	}
	if refusal.Len() != 0 {
		msg.Refusal = oai.String(refusal.String())
	}
	if hasMessage && (text.Len() != 0 || refusal.Len() == 0) {
		msg.Content.OfString = oai.String(text.String())
	}
	return msg, n, nil
}

func chatInputMessage(item modelkit.Item) (oai.ChatCompletionMessageParamUnion, error) {
	var empty oai.ChatCompletionMessageParamUnion
	parts := item.Parts
	switch item.Type {
	case "function_call_output":
		parts = item.Output
	case "message":
		if item.Role == "user" && (len(parts) != 1 || !parts[0].IsText()) {
			return chatUserParts(parts)
		}
	default:
		return empty, agents.NewUserError("chat_completions: unsupported input item %q", item.Type)
	}
	text, err := chatText(item, parts)
	if err != nil {
		return empty, err
	}
	if item.Type == "function_call_output" {
		return empty, nil
	}
	switch item.Role {
	case "system":
		return oai.SystemMessage(text), nil
	case "developer":
		return oai.DeveloperMessage(text), nil
	case "user":
		return oai.UserMessage(text), nil
	}
	return empty, agents.NewUserError("chat_completions: unsupported role %q", item.Role)
}

func chatText(item modelkit.Item, parts []modelkit.Part) (string, error) {
	var text strings.Builder
	for _, p := range parts {
		if !p.IsText() {
			return "", agents.NewUserError("chat_completions: unsupported %s part %q", item.Type, p.Type)
		}
		text.WriteString(p.Text)
	}
	return text.String(), nil
}

func chatUserParts(parts []modelkit.Part) (oai.ChatCompletionMessageParamUnion, error) {
	out := make([]oai.ChatCompletionContentPartUnionParam, 0, len(parts))
	for _, p := range parts {
		switch {
		case p.IsText():
			out = append(out, oai.TextContentPart(p.Text))
		case p.Type == "input_image" && p.ImageURL != "":
			out = append(out, oai.ImageContentPart(oai.ChatCompletionContentPartImageImageURLParam{
				URL: p.ImageURL, Detail: p.Detail,
			}))
		case p.Type == "input_file" && (p.FileID != "" || p.FileData != ""):
			var file oai.ChatCompletionContentPartFileFileParam
			if p.FileID != "" {
				file.FileID = oai.String(p.FileID)
			}
			if p.Filename != "" {
				file.Filename = oai.String(p.Filename)
			}
			if p.FileData != "" {
				file.FileData = oai.String(p.FileData)
			}
			out = append(out, oai.FileContentPart(file))
		default:
			return oai.ChatCompletionMessageParamUnion{}, agents.NewUserError("chat_completions: unsupported user part %q", p.Type)
		}
	}
	return oai.UserMessage(out), nil
}
