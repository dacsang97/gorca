package orcadserver

import "context"

// botInboundAllowed is the frozen inbound access gate signature shared by every connector
// (Slack, Telegram, Discord, Linear, GitHub, Lark, webhooks). Phase 1 fixes the contract; Phase 4
// implements the who-can-ask policy and owner-decision flow. Until then it refuses every inbound
// request (fail closed) and returns no owner note.
func botInboundAllowed(ctx context.Context, botID, connector, personID string) (allowed bool, ownerNote string) {
	return false, ""
}
