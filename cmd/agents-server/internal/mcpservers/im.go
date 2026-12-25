package mcpservers

import (
	"regexp"
	"strings"
)

// Normalize method names like chat.postMessage and CHAT_POST_MESSAGE without
// treating a user-configured server prefix as part of the method.
var imToolSeparator = regexp.MustCompile("[^a-z0-9]+")

// These names also occur on team gateways without "slack" in their name.
// Include SDK wrappers and API method names, including uploads and streams
// that can publish without ever calling chat.postMessage.
var imWrites = regexp.MustCompile(
	"(post|send|schedule|update|edit|delete|forward)(channel|thread|direct|ephemeral)?(message|reply|ephemeral|dm)|" +
		"(post|send|reply)to(channel|thread|conversation|message)|" +
		"chat(update|delete|memessage|startstream|appendstream|stopstream|unfurl)|" +
		"files(upload|getuploadurl|completeupload|share|remoteshare)|(upload|share)file|" +
		"(conversations|channels)(invite|join|kick|leave|open|create|rename|archive|unarchive|set|acceptsharedinvite)|" +
		"(invite|join|leave|create|rename|archive|unarchive)(users?)?(to)?channel|kickfromchannel|" +
		"reactions(add|remove)|(add|remove)reaction|" +
		"appspermissions(request|scopesadd)|authrevoke|(change|update|edit|add|grant|set|request)(oauth)?scope")

// Slack integrations expose both Web API methods and MCP convenience tools.
// Keep the read surface explicit. Unknown Slack operations, including generic
// API proxies, stay off even when the server declares them read-only.
var imSlackReads = regexp.MustCompile(
	"^((get|list|read|search|lookup|fetch)(publicandprivate|public|private|all)?" +
		"(channels?|conversations?|threads?|users?|messages?|files?|reactions?|members?|teams?)?" +
		"(history|replies|info|profile|members|permalink|byemail|byid)?|" +
		"(conversations|channels)(history|replies|info|list|members)|users(info|list|profileget|lookupbyemail|conversations)|" +
		"files(info|list)|reactions(get|list)|chatgetpermalink|teaminfo|authtest)$")

// BlockedInIM is shared by the tool preview and IM agent discovery. Pass the
// exposed tool name including ToolPrefix. This is a guard against accidental
// grants, not a substitute for selecting a trusted team server.
func BlockedInIM(serverName, exposedName string, slackEndpoint bool) bool {
	method := strings.TrimPrefix(exposedName, ToolPrefix(serverName))
	name := imToolSeparator.ReplaceAllString(strings.ToLower(method), "")
	if imWrites.MatchString(name) {
		return true
	}
	if slackEndpoint || strings.Contains(name, "slack") || strings.Contains(strings.ToLower(serverName), "slack") {
		action := strings.ReplaceAll(strings.TrimPrefix(name, "mcp"), "slack", "")
		return !imSlackReads.MatchString(action)
	}
	return false
}
