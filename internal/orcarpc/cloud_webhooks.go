package orcarpc

import "encoding/json"

// CloudWebhookTarget names the local automation behind a cloud subscription.
// The daemon never receives cloud account credentials or a cloud hook key.
type CloudWebhookTarget struct {
	HookID, BotID, AutomationID, Name, Agent string
	Paused, Disabled                         bool
	GraceMinutes                             int
	Rule                                     json.RawMessage
}

type CloudWebhookCall struct {
	ProfileID, HookID, BotID, AutomationID, CallID string
	ReceivedAt                                     int64
	Sample                                         bool
	Body                                           json.RawMessage
}
