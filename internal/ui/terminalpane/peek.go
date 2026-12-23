package terminalpane

import (
	"context"
	"fmt"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// PeekSession holds an isolated read-only terminal stream outside Manager so
// peeking never evicts workspace panes, steals viewport ownership, or collides
// with an open tab for the same terminal handle.
type PeekSession struct {
	Session   *PaneSession
	client    *orcarpc.Client
	ownClient bool
	closeOnce sync.Once
}

// OpenPeek attaches passively to handle on client in read-only mode. When
// ownClient is true, Close (and any attach failure) also closes client.
func OpenPeek(ctx context.Context, client *orcarpc.Client, ownClient bool, handle string, fontSize int, onDismiss func()) (*PeekSession, error) {
	if client == nil || client.Mux == nil {
		if ownClient && client != nil {
			_ = client.Close()
		}
		return nil, fmt.Errorf("host is not connected")
	}
	if fontSize == 0 {
		fontSize = 13
	}

	var termRef *terminal.Terminal
	var termMu sync.Mutex

	sess := &PaneSession{
		Handle:   handle,
		ReadOnly: true,
	}

	conn := NewOrcadTermConn(
		client.Mux,
		0,
		func(cols, rows int) {
			termMu.Lock()
			t := termRef
			termMu.Unlock()
			if t != nil {
				applyTerminalSize(t, cols, rows)
				sess.gridChanged()
			}
		},
		nil,
	)
	conn.readOnly = true
	conn.remoteViewport = client.Local == nil
	conn.handle = handle
	sess.Conn = conn

	lightTerm, darkTerm := theme.TerminalThemes()
	opts := terminal.Options{
		Conn:          conn,
		ResizeByConn:  true,
		NoExitMessage: true,
		Scrollback:    2 << 20,  // 2 MiB client scrollback cap
		ImageLimit:    32 << 20, // 32 MiB client image cap
		Font:          terminalFont(fontSize),
		Theme:         lightTerm,
		DarkTheme:     darkTerm,
		CopyOnSelect:  terminal.CopyOnSelectClipboard,
		RightClick:    terminal.RightClickIgnore,
		OnSearch: func(s terminal.SearchStatus) {
			sess.SearchInfo = s
			sess.rev.Touch()
		},
		OnPaste: func(transfer.Data) bool { return true },
		OnDrop:  func([]string) bool { return true },
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return handleReadOnlyPeekKey(sess, mods, key, onDismiss)
		},
	}

	t, err := terminal.New(opts)
	if err != nil {
		_ = conn.Close()
		if ownClient {
			_ = client.Close()
		}
		return nil, fmt.Errorf("init terminal peek: %w", err)
	}
	termMu.Lock()
	termRef = t
	termMu.Unlock()
	sess.Term = t
	conn.feedSnapshot = t.Feed

	streamID, err := client.Mux.SubscribeWithEvents(ctx, handle, 0, 0, "", conn.HandleFrame, conn.HandleMultiplexEvent)
	if err != nil {
		_ = conn.Close()
		_ = t.Close()
		if ownClient {
			_ = client.Close()
		}
		return nil, fmt.Errorf("subscribe peek %s: %w", handle, err)
	}
	conn.SetStreamID(streamID)

	return &PeekSession{
		Session:   sess,
		client:    client,
		ownClient: ownClient,
	}, nil
}

func handleReadOnlyPeekKey(sess *PaneSession, mods ui.Modifiers, key ui.Key, onDismiss func()) bool {
	if mods == 0 && key == ui.KeyEscape {
		if sess != nil && sess.SearchOpen {
			sess.closeSearch()
			return true
		}
		if onDismiss != nil {
			onDismiss()
		}
		return true
	}
	if mods&ui.Cmd != 0 {
		switch key {
		case ui.KeyC, ui.KeyA, ui.KeyF, ui.KeyG:
			return false
		}
	}
	return true
}

// Render draws the read-only peek terminal.
func (p *PeekSession) Render(pal theme.Palette) {
	if p == nil || p.Session == nil {
		return
	}
	Render(ViewProps{
		Palette: pal,
		Session: func() *PaneSession { return p.Session },
	})
}

// Close detaches the peek stream, releases the terminal, and closes an owned
// remote client if one was opened for this peek. Safe to call more than once.
func (p *PeekSession) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		if p.Session != nil {
			p.Session.close()
		}
		if p.ownClient && p.client != nil {
			_ = p.client.Close()
		}
	})
}
