package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderTopics(c *ui.Context, s *State, b Bot, cb Callbacks) {
	if cb.LoadTopics == nil {
		return
	}
	d, p := &s.Panel.prefs, cb.Palette
	if d.topics == nil {
		listing := &homeListing{loading: true}
		d.topics = listing
		cb.LoadTopics(b, func(names []string, err error) { listing.names, listing.err, listing.loading = names, err, false })
	}
	list := d.topics
	inset(c, p, "Topic files", func() {
		switch {
		case list.loading:
			panelNote(c, "Loading topics…", p)
		case list.err != nil:
			panelNote(c, list.err.Error(), p)
		case len(list.names) == 0:
			panelNote(c, "No topic files yet.", p)
		default:
			open := func(name string) { cb.OnOpenFile(b, "memory/"+name) }
			archive := false
			for _, name := range list.names {
				if name == "archive.md" {
					archive = true
					continue
				}
				if panelRow(c, "topic-"+name, name, "", icons.File, p) {
					open(name)
				}
			}
			if archive && panelRow(c, "archive", "archive.md", "Archived memories", icons.Clock, p) {
				open("archive.md")
			}
		}
		if action(c, "reload-topics", "Refresh topics", p, list.loading) {
			d.topics = nil
		}
	})
}

func renderToolDetails(c *ui.Context, s *State, b Bot, cb Callbacks, tool Tool) {
	d, p := &s.Panel.prefs, cb.Palette
	ui.Column(c).FillWidth().Padding(0, 10, 10, 10).Gap(6).Children(func() {

		ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
			ui.Text(c, tool.Detail).Font("monospace").FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap().Selectable()
			if len(tool.Env) > 0 {
				ui.Text(c, "Environment variables · "+strings.Join(tool.Env, ", ")).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			}
			if tool.Remote && tool.SignIn {
				status := "Sign-in required"
				if tool.SignedIn {
					status = "Signed in"
				}
				ui.Text(c, status).FontSize(theme.FontSM).TextColor(p.TextSecondary)
				if !tool.SignedIn && cb.OnToolSignIn != nil {
					busy := s.Busy["sign-in-"+b.ID+"-"+tool.Name]
					if action(c, "tool-sign-in", "Sign in", p, busy) {
						d.signInTool, d.address = tool.Name, ""
						cb.OnToolSignIn(b, tool, "")
					}
					if d.signInTool == tool.Name {
						panelNote(c, "If sign-in doesn’t finish, paste the address your browser landed on.", p)
						uikit.Input(c.Key("tool-callback"), &d.address, p, uikit.InputProps{Label: "Sign-in address", Placeholder: "Sign-in address"})
						if action(c, "finish-sign-in", "Finish sign-in", p, busy || strings.TrimSpace(d.address) == "") {
							cb.OnToolSignIn(b, tool, strings.TrimSpace(d.address))
							d.address = ""
						}
					}
				} else {
					d.signInTool, d.address = "", ""
				}
			}
			if tool.Problem != "" && cb.OnRefresh != nil && action(c, "recheck", "Check again", p, s.Loading) {
				cb.OnRefresh()
			}
			if cb.LoadTool != nil && action(c, "edit-tool", "Edit tool", p, false) {
				d.editor = &ToolEditor{Name: tool.Name, Remote: tool.Remote, Loading: true}
				cb.LoadTool(b, d.editor)
			}
			if tool.Pending {
				key := "approve-" + b.ID + "-" + tool.Name
				if !s.IsDesktop {
					panelNote(c, NoDesktopNote, p)
				}
				if uikit.Button(c.Key(key), "Approve", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Disabled: !s.IsDesktop || s.Busy[key] || cb.OnApproveTool == nil}).Clicked() && s.IsDesktop && cb.OnApproveTool != nil {
					s.Busy[key] = true
					cb.OnApproveTool(b, tool)
				}
			} else if tool.Problem == "" && !tool.SignIn && b.Agent != "omp" {
				uikit.Tag(c, "On", p, uikit.TagProps{Tone: uikit.ToneSuccess})
			}
		})
		if d.removeTool == tool.Name {
			panelNote(c, "Remove "+tool.Name+" from "+b.Name+"?", p)
			ui.Row(c).Gap(theme.Space2).Children(func() {
				if action(c, "keep-tool", "Cancel", p, false) {
					d.removeTool = ""
				}
				if uikit.Button(c.Key("confirm-tool"), "Remove tool", p, uikit.ButtonProps{Variant: uikit.BtnDanger}).Clicked() && cb.OnRemoveTool != nil {
					cb.OnRemoveTool(b, tool)
					d.removeTool, d.tool = "", ""
				}
			})
		} else if action(c, "remove-tool", "Remove tool…", p, false) {
			d.removeTool = tool.Name
		}
	})
}

func renderActivityDetail(c *ui.Context, s *State, b Bot, cb Callbacks) bool {
	d, p, data := &s.Panel, cb.Palette, s.Detail(b.ID)
	if d.automation != "" {
		for _, a := range data.Automations {
			if a.ID != d.automation {
				continue
			}
			panelBack(c, d, "Automation", p)
			ui.Scroll(c.Key(a.ID)).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space3).Children(func() {
					ui.Text(c, a.Name).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
					ui.Text(c, automationDetail(a)).FontSize(theme.FontSM).TextColor(p.TextMuted)
					if a.Prompt != "" {
						ui.Text(c, a.Prompt).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap().Selectable()
					}
					if a.Precheck != "" {
						inset(c, p, "Precheck", func() {
							ui.Text(c, a.Precheck).Padding(theme.Space2).Font("monospace").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap().Selectable()
						})
					}
					ui.Row(c).FillWidth().Wrap().Gap(theme.Space1).Children(func() { automationActions(c, s, b, a, p, cb) })
					if action(c, "all-tasks", "All automations", p, false) {
						cb.OnTab(TabSchedules)
					}
				})
			})
			return true
		}
		d.automation = ""
	}
	if d.suggestion != "" {
		for _, x := range data.Suggestions {
			if x.ID != d.suggestion {
				continue
			}
			panelBack(c, d, "Up next", p)
			ui.Scroll(c.Key(x.ID)).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space3).Children(func() {
					ui.Text(c, x.Title).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
					ui.Text(c, x.Why).FontSize(theme.FontBase).TextColor(p.TextSecondary).Wrap().Selectable()
					ui.Row(c).Gap(theme.Space2).Children(func() {
						for _, act := range []string{"Start", "Dismiss"} {
							if action(c, act+x.ID, act, p, s.Busy[x.ID] || act == "Start" && b.Paused) && cb.OnSuggestion != nil {
								cb.OnSuggestion(b, x.ID, strings.ToLower(act))
							}
						}
					})
				})
			})
			return true
		}
		d.suggestion = ""
	}
	return false
}
