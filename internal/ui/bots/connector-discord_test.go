package bots

import (
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type discordCall struct {
	method string
	params map[string]any
}

func discordTester(t *testing.T, b Bot, status string, answer func(method string) map[string]any) (*ui.Tester, *[]discordCall, *[][]Member, func(string)) {
	t.Helper()
	var st ConnectorStatus
	if err := json.Unmarshal([]byte(status), &st); err != nil {
		t.Fatal(err)
	}
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "Connectors")
	var calls []discordCall
	var saved [][]Member
	cb := Callbacks{
		Palette:        theme.Dark,
		LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) { done(st, nil) },
		OnDiscord: func(_ Bot, method string, params map[string]any, done func(map[string]any, error)) {
			calls = append(calls, discordCall{method, params})
			done(answer(method), nil)
		},
		OnMembers: func(_ Bot, list []Member) { saved = append(saved, list) },
		OpenURL:   func(string) {},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 360, 1400)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	return tt, &calls, &saved, click
}

func TestDiscordTokenIsSentOnceAndNotKept(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude"}
	tt, calls, _, click := discordTester(t, b, `{"services":[{"source":"discord","signedIn":false}],"connectors":[]}`, func(string) map[string]any { return nil })
	click("Discord")
	if !tt.HasText("Message Content Intent") {
		t.Fatalf("the token form does not say what to turn on: %v", tt.Texts())
	}
	if err := tt.Click("Connect"); err == nil && len(*calls) != 0 {
		t.Fatal("Connect sent an empty token")
	}
	click("Discord bot token")
	tt.Type("secret-token")
	tt.Frame()
	click("Connect")
	if len(*calls) != 1 || (*calls)[0].method != "connectToken" || (*calls)[0].params["token"] != "secret-token" {
		t.Fatalf("calls: %v", *calls)
	}
	for _, text := range tt.Texts() {
		if text == "secret-token" {
			t.Fatal("the token is still on screen after it was sent")
		}
	}
}

func TestDiscordWhoCanAskKeepsOtherPeopleWhenItChanges(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude", Members: []Member{
		{ID: "12345", Name: "Octo", Source: "github"},
		{ID: "400000000000000001", Name: "Dana", Source: "discord"},
	}}
	status := `{"services":[{"source":"discord","signedIn":true,"wakes":true,"detail":"as scout-bot; connected"}],"connectors":[{"kind":"discord","instance":"200000000000000001","place":"Team","state":"on"}]}`
	tt, calls, saved, click := discordTester(t, b, status, func(method string) map[string]any {
		switch method {
		case "guilds":
			return map[string]any{"guilds": []any{map[string]any{"guildId": "200000000000000001", "name": "Team", "joined": true}}}
		case "people":
			return map[string]any{"roles": []any{map[string]any{"id": "&500000000000000001", "name": "Maintainers"}}, "people": []any{}}
		}
		return nil
	})
	click("Discord")
	tt.Frame()
	if !tt.HasText("Maintainers") || !tt.HasText("Dana") {
		t.Fatalf("who can ask: %v", tt.Texts())
	}
	click("Add")
	if len(*saved) != 1 || len((*saved)[0]) != 3 || (*saved)[0][0].Source != "github" || (*saved)[0][2].ID != "&500000000000000001" {
		t.Fatalf("adding a role must keep the others: %v", *saved)
	}
	click("Remove")
	if len(*saved) != 2 || len((*saved)[1]) != 1 || (*saved)[1][0].Source != "github" {
		t.Fatalf("removing a Discord person must keep the GitHub one: %v", *saved)
	}
	_ = calls
}

func TestConnectorsPanelListsDiscordGitHubAndWebhooksTogether(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude"}
	// What bots.connectors answers: a service entry for each connector, whatever its state.
	tt, _, _, _ := discordTester(t, b, `{"services":[{"source":"github","signedIn":false},{"source":"discord","signedIn":false}],"connectors":[]}`, func(string) map[string]any { return nil })
	for _, row := range []string{"Discord", "GitHub", "Webhooks"} {
		if _, ok := tt.Find(row); !ok {
			t.Errorf("no %s row: %v", row, tt.Texts())
		}
	}
	if !tt.HasText("Sign in with GitHub CLI") {
		t.Errorf("a signed-out GitHub says nothing about signing in: %v", tt.Texts())
	}
}
