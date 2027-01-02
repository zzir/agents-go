// Command openapi finishes the OpenAPI 3.1 constructs swag cannot express.
// Run only through make openapi. The input is always a fresh swag document.
package main

import (
	"bytes"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

type object = map[string]any

func main() {
	const path = "internal/docs/swagger.yaml"
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var doc object
	if err = yaml.Unmarshal(data, &doc); err != nil {
		log.Fatal(err)
	}
	finish(doc)
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err = enc.Encode(doc); err != nil {
		log.Fatal(err)
	}
	if err = enc.Close(); err != nil {
		log.Fatal(err)
	}
	if err = os.WriteFile(path, out.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
}

// A missing annotation or renamed field must fail generation.
func at(m object, keys ...string) object {
	for _, key := range keys {
		next, ok := m[key].(object)
		if !ok {
			panic(fmt.Sprintf("expected object at %v (%s)", keys, key))
		}
		m = next
	}
	return m
}

func finish(doc object) {
	delete(doc, "externalDocs")
	at(doc, "components", "securitySchemes")["BearerAuth"] = object{"type": "http", "scheme": "bearer", "description": "An opaque sign-in credential or personal access token where allowed."}
	schemas := at(doc, "components", "schemas")
	fields := func(name string) object { return at(schemas, name, "properties") }
	fields("store.Task")["state"] = object{}
	maps.Copy(fields("store.TaskWithSession"), fields("store.Task"))
	for name, names := range map[string]string{
		"handler.TriggerView": "id revision target kind session_id enabled brief",
		"handler.triggerReq":  "target kind session_id enabled",
		"handler.ServerInfo":  "version timezone credentials_sealed",
		"protocol.APIError":   "code message", "handler.ErrorResponse": "error",
		"handler.IMAccount":               "id enabled owned revision status",
		"handler.NewIMConnection":         "name definition_id definition_revision",
		"handler.IMDefinitionRevision":    "definition_revision",
		"handler.imConnectionInput":       "name enabled bot_token app_token",
		"handler.IMDefinitionInput":       "name description agent_config_id",
		"handler.imDefinitionScopeChange": "scope",
		"store.IMDefinition":              "id revision name description agent_config_id scope response_mode owner_id",
		"handler.IMScheduleView":          "id account_id name revision enabled brief",
		"handler.IMScheduleFire":          "request_id",
		"handler.imScheduleInput":         "account_id name brief enabled",
		"handler.imPolicyInput":           "teams providers limit hours",
		"store.IMSitePolicy":              "revision teams providers limit hours",
		"store.IMSuspension":              "account_id revision",
		"handler.IMIntervention":          "action id reason",
		"handler.IMResolution":            "action",
		"store.IMMemoryProposal":          "id account_id session_id run_id tool_name preview created_at expires_at channel_id channel_name",
		"store.IMOutbound":                "id revision",
		"store.User":                      "id email role revision", "handler.UserLabel": "id email",
		"protocol.UserInfo": "id email role", "protocol.AuthSession": "token user", "protocol.AuthConfig": "mode",
		"handler.playgroundReq": "agent_config_id", "handler.chatgptCompleteReq": "redirect_url",
		"handler.createTokenReq": "name", "handler.exchangeReq": "code", "handler.loginReq": "token",
		"handler.createRunResp": "run_id session_id status", "handler.waitedRunResp": "run_id session_id status",
		"store.PendingToolCall":     "tool_call_id tool_name arguments",
		"handler.ApproveAllRequest": "run_id approval_id tool_call_ids",
		"handler.SetOwnerRequest":   "user_id", "handler.scopeReq": "scope", "handler.branchReq": "entry_id",
		"handler.workflowCreate": "name description steps", "handler.WorkflowInput": "name description steps", "store.WorkflowStep": "agent_config_id prompt",
		"store.Workflow":      "id name description steps budget scope created_at updated_at revision set_revision",
		"handler.SettingView": "key value revision", "handler.createSettingReq": "key value", "handler.setSettingReq": "value",
		"handler.storageView": "revision endpoint region bucket access_key_id secret_access_key public_base_url path_style", "handler.storageReq": "endpoint bucket access_key_id secret_access_key public_base_url path_style",
		"handler.providerReq": "name", "handler.ProviderInput": "name", "store.Provider": "id name type revision",
		"handler.McpServerInput": "name config", "handler.mcpServerReq": "name config", "handler.mcpServerListItem": "id name revision enabled config status",
		"handler.sandboxReq": "name type config", "store.Sandbox": "id name type config revision",
		"handler.workspaceReq": "name sandbox_id", "store.Workspace": "id name sandbox_id revision", "handler.workspaceDetail": "id name sandbox_id revision env",
		"handler.sandboxStateResp": "state", "handler.sandboxStopResp": "stopped", "handler.workspaceHostResp": "sandbox_id domain",
		"handler.sandboxTestResp": "ok", "handler.providerTestResp": "ok", "settings.Def": "key kind label group",
		"store.Session":         "id name pinned revision set_revision",
		"handler.sessionView":   "id name pinned revision set_revision created_at updated_at status pending_count",
		"handler.sessionDetail": "id name pinned revision set_revision created_at updated_at status pending_count pending",
		"handler.injectReq":     "input queue", "handler.injectResp": "run_id queue",
		"handler.approveAllResp": "approved run_id", "handler.branchResult": "leaf previous_leaf", "handler.TaskPage": "items total",
		"store.AgentConfig":  "id name model skills revision set_revision",
		"handler.AgentInput": "name model skills", "handler.agentCreate": "name model skills",
		"store.Skill": "id name revision description", "handler.skillReq": "content", "handler.skillUpdate": "content",
		"store.SkillReview": "id revision", "handler.skillImportReq": "expected url", "handler.repoScopeReq": "repo scope expected", "handler.skillOwnerReq": "user_id expected",
		"handler.GuardrailInput": "name stages mode", "store.Guardrail": "id name stages mode revision",
		"handler.memoryReq": "scope_kind key content", "handler.memoryReview": "key revision", "handler.memoryDeleteReq": "scope_kind key expected",
		"handler.MemoryFile": "id scope_kind key content revision", "handler.SessionMemoryInfo": "id key bytes written_by updated_at revision",
		"handler.MemoryPage": "files can_write can_delete", "handler.MemoryScope": "scope_kind scope_id name can_write can_delete",
		"bridge.SkillCommand": "id command name description", "handler.skillDraft": "content",
		"store.ToolBucket": "source count chars", "store.MemoryLayer": "scope chars omitted indexed",
		"store.MemoryPreview": "path",
		"handler.mcpToolInfo": "name original_name description", "handler.playgroundTool": "name",
		"providers.TypeInfo": "type", "guardrails.Def": "name description stages mode",
		"handler.attachmentResp":       "id url mime size",
		"handler.attachmentConfigResp": "enabled downscale_px max_bytes max_count",
		"store.ContextReport":          "input_tokens output_tokens cached_tokens cache_write_tokens session_input_tokens session_output_tokens compaction_enabled compaction_tokens",
		"store.Task":                   "task_id parent_session_id child_session_id status created_at updated_at",
		"store.TaskWithSession":        "task_id parent_session_id child_session_id status created_at updated_at session_name",
		"handler.authCheckResponse":    "ok",
		"handler.skillImportResp":      "repo",
		"providers.ChatGPTLoginResult": "authorize_url",
		"handler.playgroundResp":       "output duration_ms",
		"store.EntryAttachment":        "id url", "store.ManagementPreview": "id resource action scope",
		"handler.SessionApproval": "run_id session_id created_at",
	} {
		required := strings.Fields(names)
		for _, key := range required {
			at(fields(name), key)
		}
		at(schemas, name)["required"] = required
	}
	for _, name := range strings.Fields(`
		handler.sessionCreateReq handler.scopeReq handler.SetOwnerRequest handler.chatgptCompleteReq
		handler.runWorkflowReq handler.createRunReq handler.playgroundReq bridge.ModelSettings
		handler.noteDecision handler.skillDraftRequest handler.approveReq handler.rejectReq
		handler.fireReq handler.taskStopReq handler.forkReq handler.rebuildReq handler.providerTestReq
		handler.createTokenReq handler.exchangeReq handler.loginReq handler.workflowCreate
		handler.WorkflowInput store.WorkflowStep store.StepGate store.WorkflowBudget authz.Grants
		handler.AgentInput handler.agentCreate handler.agentBehavior handler.skillReq
		handler.skillUpdate store.SkillReview handler.skillImportReq handler.repoScopeReq
		handler.skillOwnerReq handler.GuardrailInput handler.memoryReq handler.memoryReview
		handler.memoryDeleteReq handler.createSettingReq handler.setSettingReq handler.storageWrite
		handler.storageReq handler.providerReq handler.ProviderInput handler.McpServerInput
		handler.mcpServerReq handler.sandboxReq handler.workspaceReq handler.sessionPatchReq
		handler.ApproveAllRequest handler.injectReq handler.branchReq handler.UserPatchRequest
		handler.IMDefinitionInput handler.imDefinitionScopeChange handler.imConnectionInput
		handler.IMDefinitionRevision handler.NewIMConnection handler.IMResolution handler.imPolicyInput
		handler.IMIntervention handler.IMScheduleFire handler.imScheduleInput handler.imManifestRequest
		handler.IMMemoryDecision
	`) {
		at(schemas, name)["additionalProperties"] = false
	}
	for _, name := range []string{"handler.sessionView", "handler.sessionDetail"} {
		at(fields(name), "status")["enum"] = strings.Fields("idle running requires_action awaiting_requester failed")
	}
	at(fields("handler.mcpServerListItem"), "status")["enum"] = strings.Fields("disabled connecting authorizing needs_auth disconnected connected")
	at(fields("handler.UserPatchRequest"), "role")["enum"] = strings.Fields("member admin")
	at(schemas, "handler.UserPatchRequest")["minProperties"] = 1
	at(schemas, "handler.sessionPatchReq")["minProperties"] = 1
	for _, name := range []string{"handler.injectReq", "handler.injectResp"} {
		at(fields(name), "queue")["enum"] = strings.Fields("steer next_turn follow_up")
	}
	at(fields("handler.injectReq"), "intent")["enum"] = strings.Fields("local slack")
	replace := at(schemas, "handler.storageWrite")
	replace["required"] = strings.Fields("action endpoint bucket access_key_id secret_access_key public_base_url path_style")
	at(replace, "properties", "action")["enum"] = []string{"replace"}
	clearSection := object{"type": "object", "additionalProperties": false, "required": []string{"action"}, "properties": object{"action": object{"type": "string", "enum": []string{"clear"}}}}
	schemas["handler.storageWrite"] = object{"oneOf": []object{replace, clearSection}}
	at(fields("handler.IMIntervention"), "action")["enum"] = strings.Fields("suspend lift release")
	at(fields("handler.createTokenReq"), "expires_in_days")["minimum"] = 0
	for _, name := range strings.Fields("store.AgentConfig handler.AgentInput handler.agentCreate") {
		at(fields(name), "skills")["type"] = []string{"array", "null"}
	}
	for _, val := range fields("store.WorkflowBudget") {
		val.(object)["minimum"] = 0
	}
	at(fields("handler.workflowCreate"), "steps")["minItems"] = 1
	at(fields("handler.WorkflowInput"), "steps")["minItems"] = 1
	for _, key := range []string{"description", "name", "prompt", "agent_config_id"} {
		name := "handler.WorkflowInput"
		if key == "prompt" || key == "agent_config_id" {
			name = "store.WorkflowStep"
		}
		at(fields(name), key)["pattern"] = `\S`
	}
	at(schemas, "authz.Action")["enum"] = strings.Fields("list read create update delete")
	delete(at(schemas, "authz.Action"), "x-enum-varnames")
	for k, a := range fields("authz.Grants") {
		if k != "enabled" {
			a.(object)["uniqueItems"] = true
		}
	}
	at(fields("handler.playgroundReq"), "input_items")["items"] = object{}
	fields("handler.playgroundResp")["output"] = object{}
	for _, name := range []string{"handler.triggerReq", "handler.TriggerView"} {
		at(fields(name), "target")["enum"] = []string{"agent", "workflow"}
		at(fields(name), "kind")["enum"] = []string{"cron", "webhook"}
	}
	// Each alternative accepts exactly one target and only cron accepts a schedule.
	var triggers []object
	for _, target := range []string{"agent", "workflow"} {
		for _, kind := range []string{"cron", "webhook"} {
			props := maps.Clone(fields("handler.triggerReq"))
			props["kind"] = object{"type": "string", "enum": []string{kind}}
			props["target"] = object{"type": "string", "enum": []string{target}}
			required := strings.Fields("kind target session_id enabled")
			if target == "agent" {
				delete(props, "workflow_id")
				required = append(required, "agent_config_id")
			} else {
				delete(props, "agent_config_id")
				required = append(required, "workflow_id")
			}
			if kind == "webhook" {
				delete(props, "schedule")
			} else {
				required = append(required, "schedule")
			}
			triggers = append(triggers, object{"type": "object", "properties": props, "additionalProperties": false, "required": required})
		}
	}
	schemas["handler.triggerReq"] = object{"oneOf": triggers}
	for _, path := range at(doc, "paths") {
		for method, op := range path.(object) {
			finishOperation(method, op.(object))
		}
	}
}

func content(media string, schema object) object { return object{media: object{"schema": schema}} }

func finishOperation(method string, op object) {
	id := op["operationId"].(string)
	responses := at(op, "responses")
	add := func(codes ...int) {
		for _, code := range codes {
			key := fmt.Sprint(code)
			if responses[key] == nil {
				responses[key] = object{"description": http.StatusText(code)}
			}
		}
	}
	params, _ := op["parameters"].([]any)
	for _, v := range params {
		p := v.(object)
		if p["name"] == "Expected-Revision" {
			add(400, 403, 404, 409)
			at(responses, "409")["description"] = "revision_conflict for an expired review, conflict for a business refusal."
		}
	}
	if op["requestBody"] != nil {
		add(413)
	}
	if op["security"] != nil {
		add(401, 429, 500, 503)
		if method != "get" {
			add(403)
		}
	}
	switch id {
	case "replaceImConnection", "applyImDefinition", "replaceImPolicy", "disableImConnection", "interveneImConnection", "patchUser":
		add(503)
		at(responses, "503")["description"] = "sync_pending means the configuration was committed. Reload it before taking further action."
	}
	switch id {
	case "login", "exchangeCode", "startOAuth", "completeOAuth":
		add(429)
	case "streamRunEvents":
		params, _ := op["parameters"].([]any)
		op["parameters"] = append(params, object{"name": "Last-Event-ID", "in": "header", "description": "Last received sequence number.", "schema": object{"type": "integer", "minimum": 0}})
	case "generatePlayground":
		at(responses, "200", "content")["text/event-stream"] = object{"schema": object{"type": "string"}}
	case "completeMcpOAuth":
		at(responses, "400")["content"] = content("text/plain", object{"type": "string"})
		return
	case "createRun":
		for _, code := range []string{"200", "202"} {
			at(responses, code)["headers"] = object{"Preference-Applied": object{"schema": object{"type": "string"}, "description": "Honored wait duration."}}
		}
	case "uploadAttachment":
		add(413)
	case "patchSession":
		add(409)
	}
	for status, r := range responses {
		if status >= "400" {
			r.(object)["content"] = content("application/json", object{"$ref": "#/components/schemas/handler.ErrorResponse"})
		}
	}
}
