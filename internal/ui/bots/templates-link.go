package bots

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func templateConnectorName(source string) string {
	switch source {
	case "github":
		return "GitHub"
	case "discord":
		return "Discord"
	case "webhook", "webhooks":
		return "Webhooks"
	}
	return strings.ToUpper(source[:1]) + source[1:]
}

func templateConnectorIcon(source string) *ui.SVG {
	switch source {
	case "github":
		return icons.GitHub
	case "discord":
		return icons.MessageSquare
	}
	return icons.Webhook
}

var templateLinkID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// templateLinkTarget reads what a link names without fetching anything: a built-in template's id,
// or gorca://template/<id>, orca://template/<id> or a template page of Orca's site. cloudShare is
// true for a bot someone shared through Orca's cloud, which GOrca does not download.
func templateLinkTarget(raw string) (id string, cloudShare bool) {
	if templateLinkID.MatchString(raw) {
		return raw, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Port() != "" {
		return "", false
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	site := scheme == "https" && (host == "app.orca.dev" || host == "app.onorca.dev" || host == "share.orca.dev" || host == "share.onorca.dev")
	switch {
	case scheme == "orca" && host == "bots" && strings.HasPrefix(path, "share/"):
		return "", true
	case site && strings.HasPrefix(path, "bots/share/"):
		return "", true
	case (scheme == "gorca" || scheme == "orca") && host == "template" && templateLinkID.MatchString(path):
		return path, false
	}
	if site {
		if prefix, value, ok := strings.Cut(path, "/"); ok && (prefix == "template" || prefix == "templates") && templateLinkID.MatchString(value) {
			return value, false
		}
	}
	return "", false
}

// applyLink turns what was pasted into the draft: a built-in template by id or link, or a bot
// config ({"name", "purpose", "templateId", "mascot"}). It answers why not, in words, when it cannot;
// the review form, not this, creates the bot.
func (d *NewBotDraft) applyLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "Paste a template link, a built-in template id, or a bot config."
	}
	var cfg struct{ Name, Purpose, TemplateID, Mascot string }
	if strings.HasPrefix(raw, "{") {
		if json.Unmarshal([]byte(raw), &cfg) != nil {
			return "That bot config is not valid JSON."
		}
		cfg.TemplateID = strings.TrimSpace(cfg.TemplateID)
	} else {
		id, cloud := templateLinkTarget(raw)
		switch {
		case cloud:
			return "GOrca does not download bots shared through Orca's cloud. Open the link in Orca, or import a bot saved on this computer."
		case id == "":
			return "That is not a template link GOrca knows. Try gorca://template/pr-review."
		}
		cfg.TemplateID = id
	}
	var t *bottemplates.Template
	if cfg.TemplateID != "" {
		if t = bottemplates.Find(cfg.TemplateID); t == nil {
			return "No built-in template is named " + cfg.TemplateID + "."
		}
	}
	mascot := strings.TrimSpace(cfg.Mascot)
	if mascot != "" && !slices.Contains(mascots, mascot) {
		return "No mascot is named " + mascot + "."
	}
	name, purpose := strings.TrimSpace(cfg.Name), strings.TrimSpace(cfg.Purpose)
	if t == nil && name == "" && purpose == "" {
		return "A bot config needs a name, a purpose or a templateId."
	}
	if t != nil {
		d.useTemplate(t)
	}
	if name != "" {
		d.Name = name
	}
	if purpose != "" {
		d.Purpose.Set(purpose)
	}
	if mascot != "" {
		d.Avatar, d.picture, d.png = "mascot:"+mascot, nil, nil
	}
	d.Panel = ""
	return ""
}

// fromLink is the From a link panel inside the templates dialog.
func (n *newBotDialog) fromLink() {
	p, v := n.p, &n.d.browser
	apply := func() {
		n.change(func() {
			if v.linkErr = n.d.applyLink(v.linkText); v.linkErr == "" {
				v.link, v.linkText = false, ""
			}
		})
	}
	ui.Column().Style(fill, style.Grow(1), style.MinHeight(0), style.Padding(18, 22), style.Gap(12)).Children(func() {
		ui.Column().Style(fill, style.MaxWidth(620), style.Gap(10)).Children(func() {
			ui.Text("Paste a built-in template's id or link (gorca://template/pr-review), or a bot config with a name, a purpose, a templateId or a mascot. Nothing is downloaded: you review the bot before it is made.").
				Style(n.small(p.TextSecondary))
			n.input(func() string { return v.linkText }, func(text string) { v.linkText, v.linkErr = text, "" }, uikit.InputProps{Label: "Template link or bot config", Placeholder: "gorca://template/pr-review", Clearable: true, AutoFocus: true}).
				OnSubmit(apply).Key("template-link")
			problem := n.read(func() string { return v.linkErr })
			ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Style(n.small(p.Danger)) })
			ui.Row().Style(style.Gap(8)).Children(func() {
				uikit.Button("Review bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Key("template-link-apply").OnClick(apply)
				uikit.Button("Import from this computer", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Key("template-link-import").OnClick(func() {
					n.change(func() {
						n.d.Panel = "import"
						if n.cb.OnImport != nil {
							n.cb.OnImport()
						}
					})
				})
			})
		})
	})
}
