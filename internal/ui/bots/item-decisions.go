package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ItemAnswer struct {
	Ask     int    `json:"ask"`
	Option  string `json:"option"`
	Skipped bool   `json:"skipped,omitempty"`
}

type ItemReply struct {
	Text    string
	Answers []ItemAnswer
	Files   []ItemAttachment
	Plain   bool
}

type decisionScope struct {
	itemFileScope
	event int64
}
type heldDecision struct {
	checked uint16
	extra   string
	words   string
	files   []ItemAttachment
	skipped bool
}

func (v *view) decisionScope(it Item) decisionScope {
	return decisionScope{itemFileScope{ui.Untrack(v.bot).MachineID, fmt.Sprintf("item-%s-%d", v.botID, it.Number)}, it.QuestionEvent}
}

func (it Item) questionSlot(index int) int {
	if slot := it.Questions[index].Slot; slot > 0 {
		return slot
	}
	return index
}

func (v *view) otherAnswerKey(it Item, index int) string {
	return fmt.Sprintf("other-%s-%d-%d-%d", v.botID, it.Number, it.QuestionEvent, it.questionSlot(index))
}

func (v *view) openDecision(it Item) int {
	held := v.s.decisions[v.decisionScope(it)]
	for i := range it.Questions {
		if _, ok := held[it.questionSlot(i)]; !ok {
			return i
		}
	}
	return -1
}

func (v *view) choiceDraft(it Item, index int) heldDecision {
	if index < 0 {
		return heldDecision{}
	}
	key := v.otherAnswerKey(it, index)
	d := &v.s.Panel
	extra := strings.TrimSpace(d.otherDrafts[key])
	mask := d.checkedDrafts[key]
	if mask == 0 {
		return heldDecision{words: extra, extra: extra}
	}
	var parts []string
	for _, opt := range orderedQuestionOptions(it.Questions[index]) {
		if mask&(1<<opt.origIdx) != 0 {
			parts = append(parts, opt.label)
		}
	}
	if extra != "" {
		parts = append(parts, extra)
	}
	return heldDecision{words: strings.Join(parts, ", "), checked: mask, extra: extra}
}

func (v *view) saveDecision(it Item, index int, answer heldDecision) {
	scope := v.decisionScope(it)
	if v.s.decisions == nil {
		v.s.decisions = make(map[decisionScope]map[int]heldDecision)
	}
	if v.s.decisions[scope] == nil {
		v.s.decisions[scope] = make(map[int]heldDecision)
	}
	v.s.decisions[scope][it.questionSlot(index)] = answer
	key := v.otherAnswerKey(it, index)
	delete(v.s.Panel.otherDrafts, key)
	delete(v.s.Panel.checkedDrafts, key)
	delete(v.s.Panel.hideReplyMark, it.Number)
}

func (v *view) holdDecision(it Item, index int, answer heldDecision) {
	scope := v.decisionScope(it)
	if index < 0 || index >= len(it.Questions) || v.s.Busy[scope.key] {
		return
	}
	v.saveDecision(it, index, answer)
	if !answer.skipped && v.openDecision(it) < 0 {
		v.sendDecisions(it)
	}
}

func (v *view) sendDecisions(it Item) {
	scope := v.decisionScope(it)
	if v.s.Busy[scope.key] || v.itemOffline() {
		return
	}
	if i := v.openDecision(it); i >= 0 {
		if draft := v.choiceDraft(it, i); draft.words != "" {
			v.saveDecision(it, i, draft)
		}
	}
	held := v.s.decisions[scope]
	var lines []string
	var reply ItemReply
	for i, q := range it.Questions {
		slot := it.questionSlot(i)
		h, ok := held[slot]
		if !ok {
			continue
		}
		reply.Answers = append(reply.Answers, ItemAnswer{Ask: slot, Option: h.words, Skipped: h.skipped})
		if !h.skipped {
			lines = append(lines, firstPlainQuestionLine(q.Text)+" → "+h.words)
			reply.Files = append(reply.Files, h.files...)
		}
	}
	if len(lines) == 0 {
		return
	}
	reply.Text = strings.Join(lines, "\n")
	v.cb.OnDecisionReply(v.bot(), it, scope.key, reply, func() { delete(v.s.decisions, scope); v.s.Rev.Touch() })
}

func (v *view) replyToDecision(it Item, text string, files []ItemAttachment) bool {
	if v.cb.OnDecisionReply == nil || it.Status != "needs_you" || len(it.Questions) == 0 {
		return false
	}
	scope := v.decisionScope(it)
	if v.s.Panel.hideReplyMark[it.Number] {
		draft := v.s.Drafts[scope.key]
		v.cb.OnDecisionReply(v.bot(), it, scope.key, ItemReply{Text: text, Plain: true, Files: files}, func() {
			if v.s.Drafts[scope.key] == draft {
				delete(v.s.Drafts, scope.key)
			}
			v.s.ClearItemFiles(scope.key, files)
		})
		return true
	}
	if len(it.Questions) == 1 {
		return false
	}
	index := v.openDecision(it)
	if index < 0 {
		return true
	}
	if strings.TrimSpace(text) == "" {
		var names []string
		for _, f := range files {
			names = append(names, f.Name)
		}
		text = strings.Join(names, ", ")
	}
	delete(v.s.Drafts, scope.key)
	v.s.ClearItemFiles(scope.key, files)
	v.holdDecision(it, index, heldDecision{words: text, files: files})
	return true
}

func (v *view) decisionSummary(item func() Item) {
	p := v.p
	type line struct {
		slot    int
		text    string
		skipped bool
	}
	lines := func() []line {
		v.s.Rev.Track()
		it := item()
		held := v.s.decisions[v.decisionScope(it)]
		var out []line
		for i, q := range it.Questions {
			slot := it.questionSlot(i)
			if h, ok := held[slot]; ok {
				out = append(out, line{slot, firstPlainQuestionLine(q.Text) + " → " + choose(h.skipped, "Skipped", h.words), h.skipped})
			}
		}
		return out
	}
	ui.For(rx.DeriveDeep(lines), func(l line) line { return l }, func(l line) {
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(5)).Children(func() {
			ui.Text(l.text).Style(grow, v.small(p.TextSecondary))
			uikit.Button(choose(l.skipped, "Undo", "Change"), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: v.read(func() bool { return v.s.Busy[v.decisionScope(item()).key] })}).Style(style.TextColor(p.TextSecondary)).OnClick(func() {
				v.change(func() {
					scope := v.decisionScope(item())
					held := v.s.decisions[scope]
					h := held[l.slot]
					if !h.skipped && (v.s.Drafts[scope.key] != "" || v.s.itemFiles[scope.itemFileScope] != nil) {
						v.s.ActionError = "Finish the current reply before changing this answer"
						return
					}
					it := item()
					if i := v.openDecision(it); i >= 0 {
						if draft := v.choiceDraft(it, i); draft.words != "" {
							v.saveDecision(it, i, draft)
						}
					}
					delete(held, l.slot)
					if !h.skipped {
						for i, q := range it.Questions {
							if it.questionSlot(i) != l.slot {
								continue
							}
							if len(h.files) > 0 || len(q.Options) == 0 {
								v.s.Drafts[scope.key] = h.words
								v.s.addItemFiles(scope.itemFileScope, h.files)
							} else {
								seed := h.words
								if h.checked != 0 {
									if v.s.Panel.checkedDrafts == nil {
										v.s.Panel.checkedDrafts = map[string]uint16{}
									}
									v.s.Panel.checkedDrafts[v.otherAnswerKey(it, i)] = h.checked
									seed = h.extra
								}
								for _, opt := range orderedQuestionOptions(q) {
									if h.words == opt.label {
										seed = ""
										break
									}
								}
								if v.s.Panel.otherDrafts == nil {
									v.s.Panel.otherDrafts = map[string]string{}
								}
								v.s.Panel.otherDrafts[v.otherAnswerKey(it, i)] = seed
							}
						}
					}
				})
			})
		})
	})
}

func (v *view) decisionFooter(item func() Item) {
	p := v.p
	ui.Show(func() bool { return len(item().Questions) > 1 }, func() {
		busy := v.busy(fmt.Sprintf("item-%s-%d", v.botID, ui.Untrack(item).Number))
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(v.read(func() string {
				it := item()
				held := v.s.decisions[v.decisionScope(it)]
				answered, skipped := 0, 0
				for _, h := range held {
					if h.skipped {
						skipped++
					} else {
						answered++
					}
				}
				return fmt.Sprintf("%d / %d answered · %d skipped", answered, len(it.Questions), skipped)
			})).Style(grow, v.small(p.TextMuted))
			uikit.Button("Send", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: v.read(func() bool {
				if busy() || v.itemOffline() {
					return true
				}
				it := item()
				if i := v.openDecision(it); i >= 0 {
					key := v.otherAnswerKey(it, i)
					if v.s.Panel.checkedDrafts[key] != 0 || strings.TrimSpace(v.s.Panel.otherDrafts[key]) != "" {
						return false
					}
				}
				for _, h := range v.s.decisions[v.decisionScope(item())] {
					if !h.skipped {
						return false
					}
				}
				return true
			})}).OnClick(func() { v.change(func() { v.sendDecisions(ui.Untrack(item)) }) })
		})
	})
}
