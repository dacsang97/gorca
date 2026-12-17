package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// BotHostAccess is one paired computer/device that may manage bots on this computer.
type BotHostAccess struct {
	DeviceID string
	Name     string
	Allowed  bool
}

// botComputersAndAccessSections draws the Bots settings sections for computers and the paired-host
// access switches (each switch is backed by the paired device's "bots-host-access" grant).
func botComputersAndAccessSections(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if cb.RenderComputers != nil {
		cb.RenderComputers(c, p)
	}
	uikit.SectionGroup(c.Key("bots-host-access"), "Bot access from paired computers", "A paired desktop can manage bots and join their rooms here only when its switch is on. Phones and paired windows can still read shared groups.", p, func() {
		if len(s.BotHostAccess) == 0 {
			uikit.SettingRow(c.Key("bots-host-access-none"), "No paired computers", "Pair a computer or share an access link in Settings → Machines first.", nil, p, nil)
			return
		}
		for _, entry := range s.BotHostAccess {
			entry := entry
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				name = entry.DeviceID
			}
			allowed := entry.Allowed
			uikit.SettingRow(c.Key("bots-host-access-"+entry.DeviceID), name, "Allow "+name+" to manage bots on this computer", nil, p, func() {
				if uikit.Switch(c.Key("bots-host-access-switch-"+entry.DeviceID), &allowed, p, uikit.SwitchProps{
					Label: "Toggle " + name + " bot access",
				}) && cb.OnSetBotsHostAccess != nil {
					cb.OnSetBotsHostAccess(entry.DeviceID, allowed)
				}
			})
		}
	})
}
