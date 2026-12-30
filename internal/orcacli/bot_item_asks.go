package orcacli

import (
	"strconv"
	"strings"
)

type botItemDecision struct {
	Text        string   `json:"text"`
	Options     []string `json:"options"`
	Recommended int      `json:"recommended,omitempty"`
	Multi       bool     `json:"multi"`
}

func groupBotItemAsks(flags []flagEntry, params map[string]any) *CLIError {
	var decisions []botItemDecision
	var current *botItemDecision
	decorated := false
	for _, flag := range flags {
		value := strings.TrimSpace(flag.val.Str)
		switch flag.name {
		case "ask":
			if value == "" {
				return newCLIError("invalid_argument", "--ask needs its question.", nil)
			}
			decisions = append(decisions, botItemDecision{Text: value, Options: []string{}})
			current = &decisions[len(decisions)-1]
			continue
		case "option", "multi", "recommended":
			if current == nil {
				return newCLIError("invalid_argument", "--"+flag.name+" goes after the --ask it belongs to.", nil)
			}
			decorated = true
		default:
			continue
		}
		switch flag.name {
		case "option":
			label, hint, _ := strings.Cut(value, "|")
			label = strings.TrimSpace(label)
			if label == "" {
				return newCLIError("invalid_argument", "--option needs a label.", nil)
			}
			if hint = strings.TrimSpace(hint); hint != "" {
				label += " | " + hint
			}
			current.Options = append(current.Options, label)
		case "multi":
			if !flag.val.IsBool {
				return newCLIError("invalid_argument", "--multi takes no value.", nil)
			}
			current.Multi = true
		case "recommended":
			index, err := strconv.Atoi(value)
			if err != nil || index < 1 || index > len(current.Options) {
				return newCLIError("invalid_argument", "--recommended takes the number of an option given before it, counting from 1.", nil)
			}
			current.Recommended = index
		}
	}
	if !decorated {
		return nil
	}
	if len(decisions) == 1 {
		// The legacy field is scalar; as with grouped questions the last recommendation wins.
		if current.Recommended != 0 {
			params["recommended"] = strconv.Itoa(current.Recommended)
		}
		return nil
	}
	for _, name := range []string{"ask", "option", "recommended", "multi"} {
		delete(params, name)
	}
	params["decisions"] = decisions
	return nil
}
