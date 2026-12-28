package slack

import (
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
)

type envelope struct {
	Type, Reason string
	EnvelopeID   string `json:"envelope_id"`
	Payload      json.RawMessage
}

// Timestamps stay decimal strings throughout. Do not round two nearby messages together.
var timestamp = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,6}$`)

type wireMessage struct {
	Type, Subtype, Channel, User, Text, TS string
	Team                                   string
	BotID                                  string `json:"bot_id"`
	AppID                                  string `json:"app_id"`
	BotProfile                             struct {
		ID      string
		AppID   string `json:"app_id"`
		UserID  string `json:"user_id"`
		TeamID  string `json:"team_id"`
		Deleted bool
	} `json:"bot_profile"`
	ChannelType string `json:"channel_type"`
	ThreadTS    string `json:"thread_ts"`
	EventTS     string `json:"event_ts"`
	Files       []wireFile
	Metadata    struct {
		Type    string          `json:"event_type"`
		Payload json.RawMessage `json:"event_payload"`
	}
}

type wireFile struct {
	ID, Name, Title, User string
	SourceTeam            string `json:"source_team"`
	UserTeam              string `json:"user_team"`
	External              bool   `json:"is_external"`
	Mode                  string `json:"mode"`
	MIME                  string `json:"mimetype"`
	FileAccess            string `json:"file_access"`
	Size                  int64  `json:"size"`
}

// sender checks that top-level IDs and the optional bot profile agree.
func (m wireMessage) sender() (user, app string, ok bool) {
	profile := m.BotProfile
	user = cmp.Or(m.User, profile.UserID)
	app = cmp.Or(m.AppID, profile.AppID)
	return user, app, m.BotID != "" && (profile.ID == "" || profile.ID == m.BotID) &&
		(profile.UserID == "" || profile.UserID == user) && (profile.AppID == "" || profile.AppID == app)
}

func (m wireMessage) human(team string) bool {
	return m.User != "" && m.User != "USLACKBOT" && m.BotID == "" && m.AppID == "" && m.Subtype != "bot_message" &&
		m.BotProfile.ID == "" && m.BotProfile.AppID == "" && m.BotProfile.UserID == "" && !m.BotProfile.Deleted &&
		m.BotProfile.TeamID == "" && (m.Team == "" || m.Team == team)
}

func (f *wireFile) ownedBy(team, user string) bool {
	return user != "" && f.User == user && !f.External &&
		(f.SourceTeam == "" || f.SourceTeam == team) && (f.UserTeam == "" || f.UserTeam == team) &&
		(f.Mode == "" || f.Mode == "hosted") && (f.FileAccess == "" || f.FileAccess == "visible")
}

func (m wireMessage) files(team string) []string {
	var names []string
	for _, file := range m.Files {
		name := "attachment"
		if file.ownedBy(team, m.User) {
			name = cmp.Or(file.Name, file.Title, name)
		}
		names = append(names, name)
	}
	return names
}

func (e envelope) event(id Identity) (Event, bool) {
	if e.Type == "interactive" {
		return e.action(id)
	}
	var p struct {
		Type           string
		TeamID         string `json:"team_id"`
		AppID          string `json:"api_app_id"`
		EventID        string `json:"event_id"`
		External       bool   `json:"is_ext_shared_channel"`
		Authorizations []struct {
			TeamID     string `json:"team_id"`
			UserID     string `json:"user_id"`
			Bot        bool   `json:"is_bot"`
			Enterprise bool   `json:"is_enterprise_install"`
		}
		Event wireMessage
	}
	if e.Type != "events_api" || json.Unmarshal(e.Payload, &p) != nil || p.Type != "event_callback" ||
		p.EventID == "" || p.TeamID != id.TeamID || p.AppID != id.AppID || p.External {
		return Event{}, false
	}
	for _, a := range p.Authorizations {
		if a.Bot && !a.Enterprise && a.TeamID == id.TeamID && a.UserID == id.BotUserID {
			return p.Event.inbound(p.EventID, id)
		}
	}
	return Event{}, false
}

func (m wireMessage) inbound(eventID string, id Identity) (Event, bool) {
	if m.User == id.BotUserID || m.User == "USLACKBOT" || m.Channel == "" {
		return Event{}, false
	}
	event := Event{EventID: eventID, EventTS: m.EventTS, ChannelID: m.Channel, ThreadTS: m.ThreadTS, UserID: m.User}
	if m.BotID != "" {
		var ok bool
		event.BotID = m.BotID
		event.BotUser, event.BotAppID, ok = m.sender()
		// A scheduled first post may itself address a peer. Leave the
		// candidate unprivileged until the service verifies the receipt.
		if m.Type != "app_mention" || (m.ThreadTS != "" && compareTS(m.TS, m.ThreadTS) < 0) ||
			m.BotID == id.BotID || event.BotUser == id.BotUserID || event.BotAppID == id.AppID ||
			!ok || m.BotProfile.Deleted || m.BotProfile.TeamID != "" && m.BotProfile.TeamID != id.TeamID {
			return Event{}, false
		}
		event.UserID = ""
	} else if !m.human(id.TeamID) {
		return Event{}, false
	}
	switch m.Type {
	case "agent_session_stopped":
		event.Type = "stop"
		return event, timestamp.MatchString(event.ThreadTS) && timestamp.MatchString(event.EventTS)
	case "app_mention":
		if m.ChannelType != "" && m.ChannelType != "channel" && m.ChannelType != "group" {
			return Event{}, false
		}
	case "message":
		switch m.ChannelType {
		case "im":
			event.DM = true
		case "channel", "group":
			// The dedicated app_mention envelope owns the receipt, regardless of arrival order.
			if strings.Contains(m.Text, "<@"+id.BotUserID+">") || strings.Contains(m.Text, "<@"+id.BotUserID+"|") ||
				strings.TrimSpace(m.Text) == "" || m.ThreadTS != "" && compareTS(m.TS, m.ThreadTS) < 0 {
				return Event{}, false
			}
			event.Ordinary = true
		default:
			return Event{}, false
		}
	default:
		return Event{}, false
	}
	switch m.Subtype {
	case "", "file_share", "thread_broadcast":
	case "bot_message":
		if m.BotID == "" {
			return Event{}, false
		}
	default:
		return Event{}, false
	}
	if event.ThreadTS == "" {
		event.ThreadTS = m.TS
	}
	event.Type = "message"
	event.TS = m.TS
	event.Text = m.Text
	if m.BotID == "" {
		event.Files = m.files(id.TeamID)
	}
	event.ImageFileIDs = m.imageCandidates(id.TeamID)
	return event, timestamp.MatchString(m.TS) && timestamp.MatchString(event.ThreadTS)
}

func (e envelope) action(id Identity) (Event, bool) {
	var p struct {
		Type          string
		AppID         string `json:"api_app_id"`
		Team, Channel struct{ ID string }
		User          struct {
			ID     string
			TeamID string `json:"team_id"`
		}
		Message   wireMessage
		Container struct {
			Type      string
			ChannelID string `json:"channel_id"`
			MessageTS string `json:"message_ts"`
			ThreadTS  string `json:"thread_ts"`
		}
		Actions []struct {
			Type, Value string
			ID          string `json:"action_id"`
			TS          string `json:"action_ts"`
		}
	}
	if json.Unmarshal(e.Payload, &p) != nil || p.Type != "block_actions" || p.AppID != id.AppID || p.Team.ID != id.TeamID ||
		p.User.ID == "" || p.User.ID == id.BotUserID || (p.User.TeamID != "" && p.User.TeamID != id.TeamID) ||
		p.Channel.ID == "" || p.Container.ChannelID != p.Channel.ID || p.Container.Type != "message" || len(p.Actions) != 1 {
		return Event{}, false
	}
	m, a := p.Message, p.Actions[0]
	// An approval sent directly to a reviewer is its own thread root.
	// Slack may omit thread_ts until the first reply to that message.
	dmRoot := (m.ThreadTS == "" || m.ThreadTS == m.TS) && isDMID(p.Channel.ID)
	if dmRoot {
		if !ReviewAction(a.ID) || (m.Channel != "" && m.Channel != p.Channel.ID) ||
			(m.ChannelType != "" && m.ChannelType != "im") || (m.Team != "" && m.Team != id.TeamID) ||
			m.BotProfile.Deleted || (m.BotProfile.TeamID != "" && m.BotProfile.TeamID != id.TeamID) {
			return Event{}, false
		}
		m.ThreadTS = m.TS
	}
	user, app, ok := m.sender()
	if !ok || m.BotID != id.BotID || (user != "" && user != id.BotUserID) || (app != "" && app != id.AppID) ||
		p.Container.MessageTS != m.TS || !timestamp.MatchString(m.TS) || !timestamp.MatchString(m.ThreadTS) ||
		(p.Container.ThreadTS != "" && p.Container.ThreadTS != m.ThreadTS) || a.Type != "button" ||
		(!dmRoot && a.ID != StopAction && a.ID != ApproveAction && a.ID != RejectAction && a.ID != CancelFollowupAction) ||
		a.Value == "" || !timestamp.MatchString(a.TS) {
		return Event{}, false
	}
	return Event{Type: "action", EventID: p.Channel.ID + ":" + m.TS + ":" + p.User.ID + ":" + a.ID + ":" + a.TS, EventTS: a.TS, ChannelID: p.Channel.ID,
		ThreadTS: m.ThreadTS, MessageTS: m.TS, UserID: p.User.ID, DM: dmRoot, ActionID: a.ID, ActionValue: a.Value}, true
}
