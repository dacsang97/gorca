package bots

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func statusTone(st string) uikit.Tone {
	switch st {
	case "needs_you":
		return uikit.ToneWarning
	case "done":
		return uikit.ToneSuccess
	case "waiting":
		return uikit.ToneInfo
	case "canceled":
		return uikit.ToneNeutral
	}
	return uikit.ToneAccent
}

// renderItems draws the bot's Items tab: Up next first, then items grouped by status with the
// owner's actions (answer, comment, reassign, snooze, mark, link). Every write is click-driven.
func renderItems(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	items := s.Detail(b.ID).Items
	if len(items) == 0 && s.Detail(b.ID).UpNext == nil && !b.LookAroundOn {
		uikit.EmptyState(c, icons.CircleCheck, "No open items", "What "+b.Name+" is doing for you, and what it needs from you, shows here.", "", p, nil)
		return
	}
	page(c, func() {
		renderUpNext(c, s, b, p, cb)
		if len(items) == 0 {
			uikit.SettingRow(c, "No items yet", "When "+b.Name+" starts something for you, it shows here.", nil, p, nil)
			return
		}
		for _, grp := range GroupedItems(items) {
			grp := grp
			uikit.SectionGroup(c, grp.Label, "", p, func() {
				for _, it := range grp.Items {
					it := it
					renderItemCard(c, s, b, it, p, cb)
				}
			})
		}
	})
}

func renderItemCard(c *ui.Context, s *State, b Bot, it Item, p theme.Palette, cb Callbacks) {
	key := itemKey(b, it)
	closed := it.Status == "done" || it.Status == "canceled"
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Border(0, p.BorderSubtle).Border(1, p.BorderSubtle).Radius(theme.RadiusMD).Background(p.BgSurface).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("#%d", it.Number)).FontSize(theme.FontSM).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, it.Title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Wrap().Grow(1).MinWidth(0)
			if it.Stale {
				uikit.Tag(c, "Stale", p, uikit.TagProps{Tone: uikit.ToneWarning})
			}
			if it.SnoozedUntil > time.Now().UnixMilli() {
				uikit.Tag(c, "Snoozed", p, uikit.TagProps{Tone: uikit.ToneNeutral})
			}
			uikit.StatusBadge(c, strings.ReplaceAll(it.Status, "_", " "), statusTone(it.Status), p)
		})
		if it.DoneMeans != "" {
			ui.Text(c, "Done means: "+it.DoneMeans).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
		if it.Description != "" {
			ui.Text(c, it.Description).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		}
		if it.WaitingOn != "" {
			ui.Text(c, "Waiting on: "+it.WaitingOn).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		}
		if it.SnoozedUntil > time.Now().UnixMilli() {
			ui.Text(c, "Snoozed until "+time.UnixMilli(it.SnoozedUntil).Format("Jan 2 15:04")).FontSize(theme.FontXS).TextColor(p.TextMuted)
		}
		// Links: chat, worktree, automation, dispatch, PR, URL or file.
		if len(it.Links) > 0 {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for _, l := range it.Links {
					l := l
					label := l.Kind + ":" + l.Ref
					if l.Kind == "pr" || l.Kind == "url" || l.Kind == "file" {
						label = l.Ref
					}
					if uikit.Button(c.Key("item-link-chip-"+key+"-"+l.Kind+"-"+l.Ref), label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemOpenLink != nil {
						cb.OnItemOpenLink(b, it, l)
					}
				}
			})
		}
		if !closed {
			if it.Status == "needs_you" {
				for qi, q := range it.Questions {
					qi, q := qi, q
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, q.Text).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
						if len(q.Options) > 0 {
							ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
								for oi, opt := range q.Options {
									label := opt
									variant := uikit.BtnDefault
									if q.Recommended == oi+1 {
										label += " (recommended)"
										variant = uikit.BtnPrimary
									}
									bkey := fmt.Sprintf("answer-%s-%d-%d-%d", b.ID, it.Number, qi, oi)
									if uikit.Button(c.Key(bkey), label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Loading: s.Busy[bkey]}).Clicked() && cb.OnAnswer != nil {
										s.Busy[bkey] = true
										cb.OnAnswer(b, it, qi, opt)
									}
								}
							})
						}
						// Free text answer: sends the owner's words as the answer.
						akey := fmt.Sprintf("free-%s-%d-%d", b.ID, it.Number, qi)
						answer := s.answerDraft(akey)
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Grow(1).MinWidth(0).Children(func() {
								uikit.Input(c.Key("free-input-"+akey), &answer, p, uikit.InputProps{Label: "Answer " + b.Name + " in your own words", Placeholder: "Write your answer…", Size: theme.SizeSM})
							})
							s.setAnswerDraft(akey, answer)
							if uikit.Button(c.Key("free-send-"+akey), "Send answer", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(answer) == ""}).Clicked() && cb.OnItemAnswerFree != nil {
								text := strings.TrimSpace(answer)
								s.setAnswerDraft(akey, "")
								cb.OnItemAnswerFree(b, it, qi, text)
							}
						})
					})
				}
			}
			// Comment, reassign, snooze, mark and link.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ckey := "comment-" + key
				comment := s.commentDraft(ckey)
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("comment-input-"+key), &comment, p, uikit.InputProps{Label: "Comment on " + it.Title, Placeholder: "Add a comment…", Size: theme.SizeSM})
				})
				s.setCommentDraft(ckey, comment)
				if uikit.Button(c.Key("comment-send-"+key), "Comment", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(comment) == ""}).Clicked() && cb.OnItemComment != nil {
					text := strings.TrimSpace(comment)
					s.setCommentDraft(ckey, "")
					cb.OnItemComment(b, it, text)
				}
			})
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				for _, cnd := range s.ReassignCandidates(b) {
					cnd := cnd
					if uikit.Button(c.Key("reassign-"+key+"-"+cnd.ID), "Reassign to "+cnd.Name, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemReassign != nil {
						cb.OnItemReassign(b, it, cnd.ID)
					}
				}
				if uikit.Button(c.Key("snooze-"+key), "Snooze 1 day", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemSnooze != nil {
					cb.OnItemSnooze(b, it, time.Now().Add(24*time.Hour).UnixMilli())
				}
				if it.Status != "planned" {
					if uikit.Button(c.Key("status-planned-"+key), "Move to planned", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemStatus != nil {
						cb.OnItemStatus(b, it, "planned")
					}
				}
				if it.Status != "waiting" {
					if uikit.Button(c.Key("status-waiting-"+key), "Waiting", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemStatus != nil {
						cb.OnItemStatus(b, it, "waiting")
					}
				}
				if it.Status != "needs_you" {
					if uikit.Button(c.Key("status-needs-"+key), "Needs you", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemStatus != nil {
						cb.OnItemStatus(b, it, "needs_you")
					}
				}
				if uikit.Button(c.Key("done-"+key), "Mark done", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() && cb.OnItemStatus != nil {
					cb.OnItemStatus(b, it, "done")
				}
				if uikit.Button(c.Key("cancel-"+key), "Cancel item", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnItemStatus != nil {
					cb.OnItemStatus(b, it, "canceled")
				}
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				lkey := "link-" + key
				link := s.linkDraft(lkey)
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("link-input-"+key), &link, p, uikit.InputProps{Label: "Link item " + it.Title, Placeholder: "chat:<id>, worktree:<id>, automation:<id>, a URL or a file path", Size: theme.SizeSM})
				})
				s.setLinkDraft(lkey, link)
				if uikit.Button(c.Key("link-send-"+key), "Link", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(link) == ""}).Clicked() && cb.OnItemLink != nil {
					ref := strings.TrimSpace(link)
					s.setLinkDraft(lkey, "")
					cb.OnItemLink(b, it, ref)
				}
			})
		}
	})
}
