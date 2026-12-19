package orcadserver

import "testing"

func TestMembersCanBeAddedOnlyFromKeptConnectorsButOldOnesStay(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Asker"})["bot"].(map[string]any)
	id := bot["id"]
	set := func(members ...map[string]any) {
		e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"members": members}})
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"members": []map[string]any{{"id": "U1", "name": "Maya", "source": "slack"}}}}, "invalid_argument")
	set(map[string]any{"id": "42", "name": "Maya", "source": "discord"})
	// A person who was added from a connector GOrca no longer has stays while others change.
	bots, err := e.srv.readBots(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, rec := findBot(bots, id.(string))
	rec["members"] = []any{map[string]any{"id": "U1", "name": "Old", "source": "slack"}}
	if err := e.srv.mutateBotDomains(t.Context(), func(d *botDomains) error {
		i, _ := findBot(d.Bots, id.(string))
		d.Bots[i] = rec
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	set(map[string]any{"id": "U1", "name": "Old", "source": "slack"}, map[string]any{"id": "43", "name": "Sam", "source": "discord"})
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"members": []map[string]any{{"id": "U1", "name": "Old", "source": "slack"}, {"id": "U2", "name": "New", "source": "telegram"}}}}, "invalid_argument")
}
