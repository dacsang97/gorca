package orcarpc

// TextAppendBases holds, for one `agentSession.subscribe` stream, the text
// each growing row had when it last crossed the stream. The sender and the
// reader keep it by the same rules as Orca's agent-session-text-append, so a
// growing reply travels as only its new text and where that text starts.
//
// A base is the row's whole text, for a reply or a reasoning row that is not
// finished. Both ends hold at most MaxTextAppendBases, dropping the oldest.
type TextAppendBases struct {
	order []string
	base  map[string]*string
	turn  map[string]string
}

// MaxTextAppendBases is how many bases a stream holds; readers already
// shipped evict past it, so a sender must never hold more.
const MaxTextAppendBases = 8

// Clear forgets every base, as a snapshot or reset frame does before its
// rows are noted.
func (b *TextAppendBases) Clear() {
	b.order = b.order[:0]
	clear(b.base)
	clear(b.turn)
}

// Remove forgets the base of a row the journal removed.
func (b *TextAppendBases) Remove(itemID string) {
	if _, held := b.base[itemID]; !held {
		return
	}
	delete(b.base, itemID)
	delete(b.turn, itemID)
	for i, id := range b.order {
		if id == itemID {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
}

// Note records the row as a frame carried it: text is its whole text and
// growing says it is a reply that may still gain text. turnID names the
// turn row the row belongs to, if any.
func (b *TextAppendBases) Note(itemID, text string, growing bool, turnID string) {
	b.Remove(itemID)
	if !growing {
		return
	}
	if b.base == nil {
		b.base = make(map[string]*string)
		b.turn = make(map[string]string)
	}
	b.base[itemID] = &text
	b.order = append(b.order, itemID)
	if turnID != "" {
		b.turn[itemID] = turnID
	}
	if len(b.order) > MaxTextAppendBases {
		oldest := b.order[0]
		b.order = b.order[1:]
		delete(b.base, oldest)
		delete(b.turn, oldest)
	}
}

// Base returns the text held for the row. It reports false when none is
// held, or when the sender let go of it.
func (b *TextAppendBases) Base(itemID string) (string, bool) {
	if text := b.base[itemID]; text != nil {
		return *text, true
	}
	return "", false
}

// ReleaseTurn lets go of the bases of the turn's rows, keeping their place
// so the sender evicts exactly as its readers do. Only a sender releases: a
// row without a base travels whole, which every reader takes.
func (b *TextAppendBases) ReleaseTurn(turnID string) {
	for id, owner := range b.turn {
		if owner == turnID {
			b.base[id] = nil
			delete(b.turn, id)
		}
	}
}

// ReleaseAll lets go of every base, as a sender does after a snapshot of a
// chat with no turn running.
func (b *TextAppendBases) ReleaseAll() {
	for id := range b.base {
		b.base[id] = nil
	}
	clear(b.turn)
}

// UTF16Len is the length of s as JavaScript counts it, the unit a text
// append's `from` is in.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
