package slack

import (
	"encoding/json"
	"regexp"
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
	BotID                                  string `json:"bot_id"`
	AppID                                  string `json:"app_id"`
	ChannelType                            string `json:"channel_type"`
	ThreadTS                               string `json:"thread_ts"`
	EventTS                                string `json:"event_ts"`
	Files                                  []struct{ Name, Title string }
	Metadata                               struct {
		Type    string               `json:"event_type"`
		Payload struct{ Ref string } `json:"event_payload"`
	}
}

func (m wireMessage) files() []string {
	var names []string
	for _, file := range m.Files {
		name := file.Name
		if name == "" {
			name = file.Title
		}
		if name == "" {
			name = "attachment"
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
	if m.User == "" || m.User == id.BotUserID || m.User == "USLACKBOT" || m.Channel == "" || m.BotID != "" || m.AppID != "" {
		return Event{}, false
	}
	event := Event{EventID: eventID, EventTS: m.EventTS, ChannelID: m.Channel, ThreadTS: m.ThreadTS, UserID: m.User}
	switch m.Type {
	case "agent_session_stopped":
		event.Type = "stop"
		return event, timestamp.MatchString(event.ThreadTS) && timestamp.MatchString(event.EventTS)
	case "app_mention":
		if m.ChannelType != "" && m.ChannelType != "channel" && m.ChannelType != "group" {
			return Event{}, false
		}
	case "message":
		if m.ChannelType != "im" {
			return Event{}, false
		}
		event.DM = true
	default:
		return Event{}, false
	}
	if m.Subtype != "" && m.Subtype != "file_share" && m.Subtype != "thread_broadcast" {
		return Event{}, false
	}
	if event.ThreadTS == "" {
		event.ThreadTS = m.TS
	}
	event.Type = "message"
	event.TS = m.TS
	event.Text = m.Text
	event.Files = m.files()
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
	if m.BotID != id.BotID || (m.User != "" && m.User != id.BotUserID) || (m.AppID != "" && m.AppID != id.AppID) ||
		p.Container.MessageTS != m.TS || !timestamp.MatchString(m.TS) || !timestamp.MatchString(m.ThreadTS) ||
		(p.Container.ThreadTS != "" && p.Container.ThreadTS != m.ThreadTS) || a.Type != "button" || a.ID != StopAction ||
		a.Value == "" || !timestamp.MatchString(a.TS) {
		return Event{}, false
	}
	return Event{Type: "action", EventID: p.Channel.ID + ":" + m.TS + ":" + a.TS, EventTS: a.TS, ChannelID: p.Channel.ID,
		ThreadTS: m.ThreadTS, MessageTS: m.TS, UserID: p.User.ID, ActionID: a.ID, ActionValue: a.Value}, true
}
