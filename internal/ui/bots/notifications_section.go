package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// notificationToggles are the three notification switches, in display order.
var notificationToggles = []struct{ Key, Title, Detail string }{
	{"needsPermission", "When it needs your permission", "When " + "the bot or a worker needs your approval."},
	{"taskComplete", "When it finishes", "When a chat, automation or worker finishes."},
	{"couldNotFinish", "When it could not finish", "When an automation run or worker fails."},
}

// renderNotificationsSection draws the three notification switches. Each toggle calls
// OnNotification, which persists the full map through bots.update.
func renderNotificationsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Notifications", "", p, func() {
		for _, n := range notificationToggles {
			n := n
			on := b.Notifications[n.Key]
			uikit.SettingRow(c, n.Title, n.Detail, nil, p, func() {
				if uikit.Switch(c.Key("notif-"+n.Key), &on, p, uikit.SwitchProps{Label: "Toggle " + n.Title}) && cb.OnNotification != nil {
					cb.OnNotification(b, n.Key, on)
				}
			})
		}
	})
}
