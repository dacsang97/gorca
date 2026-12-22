package chatpane

import (
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// GroupPost is one row of a bot group's room: the owner's message, a bot's turn, or the caption
// of what one bot did with another.
type GroupPost struct {
	ID string
	// Bot names the member whose turn this is; BotID is its face. Both are empty otherwise.
	BotID, Bot string
	// Text is the owner's words, or the caption; Tip is what a shortened caption stands for.
	Text    string
	Caption bool
	Tip     string
	// Parts are what a turn said; Note stands for them when it said nothing.
	Parts   []string
	Note    string
	Worked  time.Duration
	Working bool
	At      int64
}

// GroupRoom is what a bot group's chat shows.
type GroupRoom struct {
	Name  string
	Posts []GroupPost
	// Working says a turn is in flight, so there is something to stop.
	Working, HasOlder bool
	// Face draws a member's avatar, Faces the room's stack of them.
	Face    func(c *ui.Context, botID string, size float32)
	Faces   func(c *ui.Context)
	OnOlder func()
	// Names are the members an @Name in a message addresses.
	Names []orcarpc.MentionName
	// OnBot shows a member's details; OnTitle the room's own.
	OnBot   func(botID string)
	OnTitle func()
}

const (
	groupFaceSize float32 = 20
	// groupOlderRoom is the room over the first row for the button that loads older posts.
	groupOlderRoom float32 = 44
)

// ScrollToLatest forgets the reader's place: the pane opens at the newest row again.
func (s *SessionState) ScrollToLatest() { s.list = ui.ListState{FollowEnd: true} }

// RenderGroup draws a bot group as a chat: the timeline of its posts over the composer, both as
// a chat's own. s keeps the draft and the reader's place; cb.OnSend posts to the room and
// cb.OnStop stops its turns.
func RenderGroup(c *ui.Context, s *SessionState, room GroupRoom, cb Callbacks) {
	p := cb.Palette
	s.syncGroup(room, cb.Offline)
	s.MDOpts.LinkColor = func(dest string) (ui.Color, bool) {
		return p.Accent, strings.HasPrefix(dest, MentionScheme)
	}
	cb.BotName = room.Name

	root := ui.Column(c).Fill().Background(p.ChatCanvas)
	s.bounds = root.LayoutBounds()
	if s.f.working && cb.OnStop != nil && root.Shortcut(0, ui.KeyEscape) {
		cb.OnStop(s.SessionID)
	}
	s.focusFree = root.FocusWithin() || !c.Root().FocusWithin()
	root.Children(func() {
		ui.Row(c).FillWidth().Height(theme.HeaderH).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			title := nameButton(c.Key("room-title"), "Show "+room.Name+" details", room.OnTitle != nil, p)
			title.Children(func() {
				if room.Faces != nil {
					room.Faces(c)
				}
				ui.Text(c, room.Name).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine()
			})
			if room.OnTitle != nil && title.Clicked() {
				room.OnTitle()
			}
		})
		renderGroupTimeline(c, s, room, cb)
		renderComposer(c, s, cb)
	})
}

// syncGroup makes the room's posts the pane's rows, in place of a journal's.
func (s *SessionState) syncGroup(room GroupRoom, offline bool) {
	rows := make([]*orcarpc.ChatItem, len(room.Posts))
	byID := make(map[string]*orcarpc.ChatItem, len(rows))
	for i, post := range room.Posts {
		body := orcarpc.ChatBody{Kind: "message", Role: "user", Blocks: []orcarpc.ChatBlock{{Type: "text", Text: post.Text}}}
		switch {
		case post.Caption:
			body = orcarpc.ChatBody{Kind: "status", Text: post.Text}
		case post.Bot != "":
			body.Role, body.Blocks[0].Text = "assistant", strings.Join(post.Parts, "\n\n")
		}
		rows[i] = &orcarpc.ChatItem{ItemID: post.ID, ObservedAt: post.At, Body: body}
		byID[post.ID] = rows[i]
	}
	if !slices.Equal(s.mentions, room.Names) {
		s.mentions, s.linked = room.Names, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tl = timeline{rows: rows, byID: byID, latest: -1}
	f := &s.f
	f.built, f.link = true, linkLive
	f.working = room.Working && !offline
	f.reachable, f.canSend = !offline, !offline
	f.hasOlder = room.HasOlder
	f.sending, f.notice = s.sending, s.notice
	if restore := s.restore; restore != nil {
		s.restore = nil
		s.putBack(restore)
	}
}

func renderGroupTimeline(c *ui.Context, s *SessionState, room GroupRoom, cb Callbacks) {
	p := cb.Palette
	viewport := ui.Column(c).FillWidth().Grow(1).MinHeight(0)
	viewport.Children(func() {
		if len(room.Posts) == 0 {
			uikit.EmptyState(c, icons.MessageSquare, room.Name, "Mention bots with @Name or @everyone.", "", p, nil)
			return
		}
		s.list.FollowEnd = true
		s.list.Key = func(i int) any { return room.Posts[i].ID }
		top := float32(listPadY)
		if room.HasOlder {
			top = groupOlderRoom
		}
		nearEnd := false
		ui.List(c, &s.list, len(room.Posts), func(i int) {
			ui.Row(c).FillWidth().PaddingX(16).Justify(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(contentWidth).Children(func() {
					renderGroupPost(c, s, room, i, cb)
				})
				if i == len(room.Posts)-1 {
					nearEnd = ui.Box(c).Absolute().Right(0).Bottom(0).Left(0).Height(1).
						InViewMargin(0, 0, jumpAfter-listPadY, 0)
				}
			})
		}).Fill().Padding(top, 0, listPadY, 0)

		first, last := s.list.Visible()
		shown := last >= first
		if shown && first == 0 && room.HasOlder && room.OnOlder != nil {
			ui.Row(c).Absolute().Top(8).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
				if uikit.Button(c.Key("older"), "Load earlier messages", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					room.OnOlder()
				}
			})
		}
		renderJump(c, s, shown && !s.list.AtEnd() && !nearEnd, p)
	})
}

func renderGroupPost(c *ui.Context, s *SessionState, room GroupRoom, row int, cb Callbacks) {
	p := cb.Palette
	post, it := room.Posts[row], s.tl.rows[row]
	switch {
	case post.Caption:
		ui.Row(c).FillWidth().PaddingY(8).Justify(ui.Center).Children(func() {
			line := ui.Text(c, post.Text).FontSize(theme.FontXS).TextColor(p.TextMuted).TextAlign(ui.Center).Wrap()
			if post.Tip != "" {
				line.Tooltip(post.Tip)
			}
		})
	case post.Bot == "":
		renderUser(c, s, it, row, p)
	default:
		renderGroupTurn(c, s, room, post, it, row, cb)
	}
}

// renderGroupTurn is a member's turn: who, how long it worked and a way to mention it, then its
// words with a reply's actions.
func renderGroupTurn(c *ui.Context, s *SessionState, room GroupRoom, post GroupPost, it *orcarpc.ChatItem, row int, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().PaddingY(8).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Height(theme.ControlMD).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
			who := nameButton(c.Key("who"), "Show "+post.Bot, room.OnBot != nil && post.BotID != "", p).MarginLeft(-4)
			who.Children(func() {
				if room.Face != nil {
					room.Face(c, post.BotID, groupFaceSize)
				}
				ui.Text(c, post.Bot).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0)
			})
			if room.OnBot != nil && post.BotID != "" && who.Clicked() {
				room.OnBot(post.BotID)
			}
			switch {
			case post.Working:
				uikit.Spinner(c, 11, p.TextMuted)
				ui.Text(c, "Working…").FontSize(theme.FontBase).TextColor(p.TextMuted)
			case post.Worked > 0:
				ui.Text(c, "Worked for "+formatDuration(max(post.Worked, time.Second))).FontSize(theme.FontBase).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			}
			ui.Box(c).Grow(1)
			if uikit.ActionIcon(c.Key("mention"), icons.ChatReply, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Reply to " + post.Bot}).Clicked() {
				s.mention(post.Bot)
			}
		})
		if len(post.Parts) == 0 {
			ui.Text(c, post.Note).FontSize(theme.FontBase).TextColor(p.TextMuted).Wrap()
			return
		}
		for i, part := range post.Parts {
			markdown.View(c.Key(i), s.linkMentions(part), s.mdOpts(p)).FillWidth()
		}
		turn := cb
		turn.BotName, turn.RenderFork = post.Bot, nil
		renderMessageActions(c, s, it, row, false, true, turn)
	})
}

// nameButton holds a face and a name, and presses as one when clickable.
func nameButton(c *ui.Context, label string, clickable bool, p theme.Palette) ui.Element {
	if !clickable {
		return ui.Row(c).PaddingX(4).Gap(theme.Space2).AlignItems(ui.Center).Shrink(1).MinWidth(0)
	}
	b := ui.ButtonBase(c).Label(label).Height(theme.ControlMD).PaddingX(4).Gap(theme.Space2).Radius(theme.RadiusMD).
		AlignItems(ui.Center).Shrink(1).MinWidth(0).Cursor(ui.CursorPointer)
	if b.Hovered() || b.FocusVisible() {
		b.Background(p.FillTertiary)
	}
	return b
}

// MentionScheme starts the link an @Name in a member's reply becomes; a member's id follows.
const MentionScheme = "mention:"

var mentionLabel = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`)

// linkMentions is text with each @Name of a member made a link to them, in bold.
func (s *SessionState) linkMentions(text string) string {
	if linked, ok := s.linked[text]; ok {
		return linked
	}
	var out strings.Builder
	last := 0
	for _, m := range orcarpc.FindMentions(text, s.mentions) {
		if m.Start > 0 && text[m.Start-1] == '[' {
			continue // already a link's words
		}
		id := "" // @everyone leads to the room's own panel
		if !m.Everyone {
			id = m.IDs[0]
		}
		out.WriteString(text[last:m.Start])
		out.WriteString("[**" + mentionLabel.Replace(text[m.Start:m.End]) + "**](" + MentionScheme + id + ")")
		last = m.End
	}
	linked := text
	if last > 0 {
		out.WriteString(text[last:])
		linked = out.String()
	}
	if s.linked == nil {
		s.linked = map[string]string{}
	}
	s.linked[text] = linked
	return linked
}

// mentionSpans is the owner's words with each @Name of a member marked; nil when none is named.
func (s *SessionState) mentionSpans(text string, color ui.Color) []ui.Span {
	var spans []ui.Span
	last := 0
	for _, m := range orcarpc.FindMentions(text, s.mentions) {
		spans = append(spans, ui.Span{Text: text[last:m.Start]}, ui.Span{Text: text[m.Start:m.End], Color: color, Weight: theme.WeightSemibold})
		last = m.End
	}
	if spans != nil {
		spans = append(spans, ui.Span{Text: text[last:]})
	}
	return spans
}

// Draft is the message being written.
func (s *SessionState) Draft() string { return s.composer.String() }

// mention adds "@name " to the message being written.
func (s *SessionState) mention(name string) {
	text := s.composer.String()
	if text != "" && !strings.HasSuffix(text, " ") && !strings.HasSuffix(text, "\n") {
		text += " "
	}
	s.composer.Set(text + "@" + name + " ")
	s.focusComposer, s.caretToEnd = true, true
}
