package orcacli

import (
	"strings"
	"testing"
)

func TestBotCommandsMapToOrcaMethods(t *testing.T) {
	cases := map[string]string{
		"bot new-chat":         "bots.chat.reset",
		"bot chats":            "bots.chats",
		"bot chats open sess1": "bots.chats.open",
		"bot list":             "bots.list",
		"bot reply --text hi":  "connector.reply",
		"bot work list":        "bots.work.list",
		"bot work forget":      "bots.work.forget",
	}
	for argv, want := range cases {
		parsed := NormalizeCommandPositionals(CommandSpecs(), ParseArgs(strings.Fields(argv), CommandSpecs()))
		method, _, _, err := mapCLICommandToRPC(strings.Join(parsed.CommandPath, " "), parsed, ".", strings.NewReader(""))
		if err != nil || method != want {
			t.Errorf("%s -> %q (%v), want %q", argv, method, err, want)
		}
	}
}

func TestBotReplyCarriesTheChatsToolToken(t *testing.T) {
	for _, m := range []string{"connector.reply", "bots.work.forget", "bots.items.add"} {
		if !botCallerMethod(m) {
			t.Errorf("%s does not get the caller's tool token", m)
		}
	}
	if botCallerMethod("worktree.ps") {
		t.Error("worktree.ps gets a tool token")
	}
}

func TestBotMemoryForgetMapsToItsMethod(t *testing.T) {
	specs := effectiveCommandSpecs()
	p := NormalizeCommandPositionals(specs, ParseArgs([]string{"bot", "memory", "forget", "--fact", "staging deploy"}, specs))
	m, params, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader(""))
	if err != nil || m != "bots.memory.forget" || params.(map[string]any)["fact"] != "staging deploy" {
		t.Fatalf("bot memory forget: %q %+v %v", m, params, err)
	}
}

func TestBotLookAroundCommandsMapToTheirMethods(t *testing.T) {
	specs := effectiveCommandSpecs()
	p := NormalizeCommandPositionals(specs, ParseArgs([]string{"bot", "look-around", "set", "--on", "--every", "twice-daily", "--every-day", "--focus", "PRs"}, specs))
	m, params, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader(""))
	got, _ := params.(map[string]any)
	if err != nil || m != "bots.lookAround.set" || got["on"] != true || got["everyDay"] != true || got["every"] != "twice-daily" || got["focus"] != "PRs" {
		t.Fatalf("bot look-around set: %q %+v %v", m, params, err)
	}
	p = NormalizeCommandPositionals(specs, ParseArgs([]string{"bot", "suggest", "--title", "Review #12", "--why", "w", "--ask", "a"}, specs))
	if m, _, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader("")); err != nil || m != "bots.suggest" {
		t.Fatalf("bot suggest: %q %v", m, err)
	}
}

func TestReadOnlyRunCommandsAreReads(t *testing.T) {
	for _, key := range []string{"bot suggest", "bot item list", "worktree ps", "automations list"} {
		if !readOnlyRunCommands[key] {
			t.Errorf("%s is refused to a look", key)
		}
	}
	for _, key := range []string{"orchestration send", "orchestration worker-start", "bot item add", "bot reply", "automations create", "bot look-around set", "bot memory forget", "terminal send", "skills install"} {
		if readOnlyRunCommands[key] {
			t.Errorf("%s is allowed to a look", key)
		}
	}
}

func TestBotToolsCommandsMapToTheirMethods(t *testing.T) {
	specs := effectiveCommandSpecs()
	for argv, want := range map[string]string{
		"bot tools":                      "bots.tools.list",
		"bot tools add https://mcp.x.io": "bots.tools.add",
		"bot tools rm notion":            "bots.tools.remove",
		"bot tools connect notion":       "bots.tools.connect",
	} {
		p := NormalizeCommandPositionals(specs, ParseArgs(strings.Fields(argv), specs))
		if m, _, _, err := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader("")); err != nil || m != want {
			t.Errorf("%s -> %q (%v), want %q", argv, m, err, want)
		}
	}
	p := NormalizeCommandPositionals(specs, ParseArgs([]string{"bot", "tools", "add", "npx -y @notionhq/notion-mcp-server", "--name", "notion"}, specs))
	if _, params, _, _ := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader("")); params.(map[string]any)["source"] != "npx -y @notionhq/notion-mcp-server" || params.(map[string]any)["name"] != "notion" {
		t.Errorf("add params: %+v", params)
	}
	p = NormalizeCommandPositionals(specs, ParseArgs([]string{"bot", "tools", "connect", "notion", "--finish", "http://127.0.0.1:5/callback?code=x&state=y"}, specs))
	m, params, _, _ := mapCLICommandToRPC(strings.Join(p.CommandPath, " "), p, ".", strings.NewReader(""))
	if got := params.(map[string]any); m != "bots.tools.finishSignIn" || got["address"] != "http://127.0.0.1:5/callback?code=x&state=y" || got["name"] != "notion" {
		t.Errorf("finish: %s %+v", m, params)
	}
}
