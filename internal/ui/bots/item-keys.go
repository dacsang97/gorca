package bots

import "github.com/egoist/mygo/ui"

const (
	ItemBack = iota
	ItemPrevious
	ItemNext
	itemActionCount
)

// ItemKeys holds the active bindings. A cleared shortcut stays unbound;
// Escape is a separate, always available way to leave the item.
type ItemKeys [itemActionCount]ui.KeyShortcut

func DefaultItemKeys() ItemKeys {
	back := ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}
	if ui.Cmd == ui.Super {
		back = ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBracketLeft}
	}
	return ItemKeys{
		ItemBack:     back,
		ItemPrevious: {Mods: ui.Cmd | ui.Alt, Key: ui.KeyUp},
		ItemNext:     {Mods: ui.Cmd | ui.Alt, Key: ui.KeyDown},
	}
}

func (v *view) itemKeys() ItemKeys {
	if v.cb.ItemKeys != nil {
		return *v.cb.ItemKeys
	}
	return DefaultItemKeys()
}

func itemKeyTip(title string, key ui.KeyShortcut) string {
	if key.IsZero() {
		return title
	}
	return title + "  " + key.String()
}
