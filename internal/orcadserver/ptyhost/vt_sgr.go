package ptyhost

import (
	"strconv"
	"strings"
)

// sgrPen is the graphic rendition in effect, kept as state rather than as a
// growing list of codes: a program that only switches attributes off (22, 27,
// 39, 49, …) and never sends a full reset — as TUIs such as Claude Code do —
// must not accumulate codes, and an RGB component must never be read as an
// attribute of its own.
type sgrPen struct {
	attrs   uint32 // bit n set: attribute code n (1..9, 21, 53) is on
	ulStyle string // underline with a style subparameter, e.g. "4:3"
	fg      string // canonical color: "31", "91", "38;5;n" or "38;2;r;g;b"
	bg      string
	ul      string // underline color: "58;5;n" or "58;2;r;g;b"
}

var sgrAttrCodes = [...]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 21, 53}

func (p *sgrPen) set(code int)   { p.attrs |= 1 << code }
func (p *sgrPen) clear(code int) { p.attrs &^= 1 << code }

func (p sgrPen) String() string {
	var parts []string
	for _, code := range sgrAttrCodes {
		if p.attrs&(1<<code) == 0 {
			continue
		}
		if code == 4 && p.ulStyle != "" {
			parts = append(parts, p.ulStyle)
			continue
		}
		parts = append(parts, strconv.Itoa(code))
	}
	for _, color := range [...]string{p.fg, p.bg, p.ul} {
		if color != "" {
			parts = append(parts, color)
		}
	}
	return strings.Join(parts, ";")
}

// applySGR folds one SGR parameter list into the current pen.
func (v *vtState) applySGR(clean string) {
	v.curPen.apply(clean)
	v.curSGR = v.curPen.String()
	v.curSGRID = v.internSGRLocked(v.curSGR)
}

func parseSGRPen(canonical string) sgrPen {
	var pen sgrPen
	if canonical != "" {
		pen.apply(canonical)
	}
	return pen
}

func (p *sgrPen) apply(params string) {
	if params == "" {
		*p = sgrPen{}
		return
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		part := parts[i]
		if strings.Contains(part, ":") {
			p.applyColon(part)
			continue
		}
		code, err := strconv.Atoi(part)
		if part == "" {
			code, err = 0, nil
		}
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			*p = sgrPen{}
		case code == 4:
			p.set(4)
			p.ulStyle = ""
		case code >= 1 && code <= 9, code == 21, code == 53:
			p.set(code)
		case code == 22:
			p.clear(1)
			p.clear(2)
		case code == 23:
			p.clear(3)
		case code == 24:
			p.clear(4)
			p.clear(21)
			p.ulStyle = ""
		case code == 25:
			p.clear(5)
			p.clear(6)
		case code == 27:
			p.clear(7)
		case code == 28:
			p.clear(8)
		case code == 29:
			p.clear(9)
		case code == 55:
			p.clear(53)
		case code >= 30 && code <= 37, code >= 90 && code <= 97:
			p.fg = part
		case code == 39:
			p.fg = ""
		case code >= 40 && code <= 47, code >= 100 && code <= 107:
			p.bg = part
		case code == 49:
			p.bg = ""
		case code == 59:
			p.ul = ""
		case code == 38 || code == 48 || code == 58:
			color, used := extendedColor(code, parts[i+1:])
			i += used
			p.setColor(code, color)
		}
	}
}

// extendedColor reads the ";5;n" or ";2;r;g;b" tail of 38/48/58 and returns
// how many parameters it consumed. A malformed tail consumes what it names so
// its numbers are never taken for attributes.
func extendedColor(code int, rest []string) (string, int) {
	if len(rest) == 0 {
		return "", 0
	}
	prefix := strconv.Itoa(code)
	switch rest[0] {
	case "5":
		if len(rest) < 2 || !isColorComponent(rest[1]) {
			return "", min(len(rest), 2)
		}
		return prefix + ";5;" + rest[1], 2
	case "2":
		if len(rest) < 4 || !isColorComponent(rest[1]) || !isColorComponent(rest[2]) || !isColorComponent(rest[3]) {
			return "", min(len(rest), 4)
		}
		return prefix + ";2;" + rest[1] + ";" + rest[2] + ";" + rest[3], 4
	}
	return "", 1
}

// applyColon handles ITU T.416 subparameters: "38:2::r:g:b", "38:2:r:g:b",
// "38:5:n" and underline styles such as "4:3".
func (p *sgrPen) applyColon(part string) {
	sub := strings.Split(part, ":")
	code, err := strconv.Atoi(sub[0])
	if err != nil {
		return
	}
	switch code {
	case 4:
		if len(sub) > 1 && sub[1] == "0" {
			p.clear(4)
			p.ulStyle = ""
			return
		}
		p.set(4)
		p.ulStyle = ""
		if len(sub) > 1 && isColorComponent(sub[1]) && sub[1] != "1" {
			p.ulStyle = "4:" + sub[1]
		}
	case 38, 48, 58:
		args := sub[1:]
		if len(args) >= 5 && args[0] == "2" {
			args = append([]string{"2"}, args[2:5]...) // drop the color-space id
		}
		color, _ := extendedColor(code, args)
		p.setColor(code, color)
	}
}

func (p *sgrPen) setColor(code int, color string) {
	if color == "" {
		return
	}
	switch code {
	case 38:
		p.fg = color
	case 48:
		p.bg = color
	case 58:
		p.ul = color
	}
}

func isColorComponent(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 0 && n <= 255
}
