package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestPersonalAccountGrants(t *testing.T) {
	ctx := t.Context()
	st, team := testIMAccount(t)
	a := &IMAccount{Name: "personal", OwnerID: team.OwnerID, Access: "personal", Members: StringList{"U1"}}
	for _, change := range []func(*IMAccount){
		func(x *IMAccount) { x.Members = nil },
		func(x *IMAccount) { x.Members = StringList{"U1", "U2"} },
		func(x *IMAccount) { x.Members = StringList{"U1,U2"} },
		func(x *IMAccount) { x.Channels = StringList{"C1"} },
		func(x *IMAccount) { x.Approvers = StringList{"U2"} },
		func(x *IMAccount) { x.DMApprover = "U2" },
		func(x *IMAccount) { x.WorkspaceID = NewID() },
		func(x *IMAccount) { x.TaskAgents = StringList{team.AgentConfigID} },
		func(x *IMAccount) { x.TaskWorkflows = StringList{NewID()} },
		func(x *IMAccount) { x.TaskCommands = true },
		func(x *IMAccount) { x.AllowScheduledPeers = true },
		func(x *IMAccount) { x.Peers = StringList{team.ID} },
	} {
		bad := *a
		change(&bad)
		if err := st.IM.SaveAccount(ctx, &bad, "********"); !errors.Is(err, ErrIMAccess) {
			t.Fatal("unsafe personal account accepted", err)
		}
	}
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal("draft", err)
	}
	a.Members, a.Approvers = StringList{"U2"}, StringList{"U2"}
	m := &McpServerConfig{Name: "slack", OwnerID: a.OwnerID, Enabled: true,
		Config: json.RawMessage(`{"endpoint":"https://MCP.Slack.com.:443/mcp","auth_mode":"oauth"}`)}
	if err := st.McpServers.Create(ctx, m); err != nil {
		t.Fatal(err)
	}
	a.AgentConfigID, a.MCPServers = team.AgentConfigID, StringList{m.ID}
	if err := st.IM.SaveAccount(ctx, a, "********"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("MCP not selected on agent", err)
	}
	agent, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Tools = a.MCPServers
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}
	a.Enabled, a.BotToken, a.AppToken = true, "bot", "app"
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A2", "B2", "UB2"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	current, err := st.IM.CheckAccount(ctx, a.ID, a.Version)
	if err != nil || current.PersonalUser() != "U2" || !current.AllowsMCP(m) {
		t.Fatal("missing personal grant", err)
	}
	for _, change := range []func(*IMAccount){
		func(x *IMAccount) { x.Members, x.Approvers = nil, nil },
		func(x *IMAccount) { x.Members, x.Approvers = StringList{"U3"}, nil },
		func(x *IMAccount) { x.Access, x.MCPServers = "listed", nil },
	} {
		bad := *a
		change(&bad)
		if err := st.IM.SaveAccount(ctx, &bad, "********"); !errors.Is(err, ErrIMAccess) {
			t.Fatal("changed a pinned personal audience", err)
		}
	}
	team.Access, team.Members = "personal", StringList{"U2"}
	if err := st.IM.SaveAccount(ctx, team, "********"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("reused team histories in personal mode", err)
	}
	a.BotToken, a.AppToken = "rotated-bot", "rotated-app"
	if err := st.IM.SaveAccount(ctx, a, "********"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.CheckAccount(ctx, a.ID, a.Version); !errors.Is(err, ErrIMAccess) {
		t.Fatal("replacement credentials must be verified", err)
	}
	swapped := *a
	swapped.TeamID = "different"
	if err := st.IM.Verify(ctx, &swapped); !errors.Is(err, ErrIMAccess) {
		t.Fatal("swapped Slack team for a pinned member", err)
	}
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.CheckMCPAccount(ctx, a.ID, a.Version, m.ID); err != nil {
		t.Fatal(err)
	}
	agent.Tools = nil
	if err := st.AgentConfigs.Update(ctx, agent.ID, agent, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.CheckMCPAccount(ctx, a.ID, a.Version, m.ID); !errors.Is(err, ErrIMAccess) {
		t.Fatal("agent removed a server but a cached IM tool could still use it", err)
	}
	if err := st.IM.SaveAccount(ctx, a, "********"); !errors.Is(err, ErrIMAccess) {
		t.Fatal("stale personal MCP selection accepted on save", err)
	}
	checkPersonalTurnsWithoutMCP(t, st.IM, a)
	if err := st.AgentConfigs.SetScope(ctx, a.AgentConfigID, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IM.CheckAccount(ctx, a.ID, a.Version); !errors.Is(err, ErrIMAccess) {
		t.Fatal("personal agent published but still active", err)
	}
}

func checkPersonalTurnsWithoutMCP(t *testing.T, db *IMStore, a *IMAccount) {
	t.Helper()
	ctx := t.Context()
	in := &IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "D1", DM: true,
		UserID: a.PersonalUser(), ThreadTS: "100.001", TS: "100.001"}
	if err := db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	place := &IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, DM: true, UserID: in.UserID}
	thread, err := db.Attach(ctx, in, place, "topic", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &IMRun{ID: NewID(), SessionID: thread.SessionID, SessionGen: thread.SessionGen, AccountID: a.ID, PlaceID: place.ID,
		AgentConfigID: a.AgentConfigID, InboundID: in.ID, Source: "slack", Destination: "thread",
		Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Version: a.Version}
	if err := db.Claim(ctx, r); err != nil {
		t.Fatal("stale MCP selection blocked a new DM", err)
	}
	def := &IMSchedule{OwnerID: a.OwnerID, AccountID: a.ID, Name: "Catch up", Schedule: "@hourly", Brief: "Inbox",
		DM: true, UserID: in.UserID, ChannelID: in.ChannelID, Digest: true, Silent: true, Enabled: true}
	if err := db.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal("stale MCP selection blocked a new schedule", err)
	}
	digestStart(t, db, def)
}

func TestPersonalMCPVisibility(t *testing.T) {
	a := IMAccount{Access: "personal", Members: StringList{"W1"}, OwnerID: "owner", MCPServers: StringList{"server"}}
	m := McpServerConfig{ID: "server", OwnerID: a.OwnerID, Scope: ScopePrivate, Enabled: true,
		Config: json.RawMessage(`{"endpoint":"https://MCP.Slack.com.:443/mcp","auth_mode":"oauth"}`)}
	if !a.AllowsMCP(&m) || IsSlackEndpoint("https://mcp.slack.com.example.com/mcp") {
		t.Fatal("Slack hostname matching")
	}
	for _, change := range []func(*McpServerConfig){
		func(x *McpServerConfig) { x.Enabled = false },
		func(x *McpServerConfig) { x.ID = "unlisted" },
		func(x *McpServerConfig) { x.OwnerID = "another" },
		func(x *McpServerConfig) { x.Scope = ScopeGlobal },
		func(x *McpServerConfig) {
			x.Config = json.RawMessage(`{"endpoint":"https://mcp.slack.com/mcp","auth_mode":"header"}`)
		},
	} {
		bad := m
		change(&bad)
		if a.AllowsMCP(&bad) {
			t.Fatal("invalid personal MCP grant")
		}
	}
	m.Config = json.RawMessage(`{"endpoint":"https://example.com/mcp"}`)
	team := a
	team.Access = "listed"
	if !a.AllowsMCP(&m) || team.AllowsMCP(&m) {
		t.Fatal("private MCP exposed to team, or hidden from owner")
	}
	m.Scope = ScopeGlobal
	if !a.AllowsMCP(&m) || !team.AllowsMCP(&m) {
		t.Fatal("shared non-Slack server lost")
	}
}
