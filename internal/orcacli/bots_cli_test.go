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
