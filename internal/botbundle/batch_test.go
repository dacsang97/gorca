package botbundle

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBatchKeepsBotsAndFolders(t *testing.T) {
	bot := func(name string) Bundle {
		return Bundle{Manifest: Manifest{Bot: Bot{Name: name, Agent: "claude"}}, Files: map[string][]byte{SoulName: []byte(name)}}
	}
	data, err := WriteBatch([]Bundle{bot("Scout"), bot("scout"), bot("a/b")}, []BatchFolder{{Name: "Work", Icon: "globe", Bots: []int{0, 2}}}, time.Unix(1e9, 0))
	if err != nil {
		t.Fatal(err)
	}
	bots, folders, err := ReadBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range bots {
		one, err := Read(b.Zip)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, b.FileName+"="+string(one.Files[SoulName]))
	}
	if want := []string{"Scout.gorca-bot.zip=Scout", "scout 2.gorca-bot.zip=scout", "a-b.gorca-bot.zip=a/b"}; !slices.Equal(names, want) {
		t.Errorf("bots: %q", names)
	}
	if len(folders) != 1 || folders[0].Name != "Work" || folders[0].Icon != "globe" || !slices.Equal(folders[0].Bots, []int{0, 2}) {
		t.Errorf("folders: %+v", folders)
	}
	if _, err := Read(data); !errors.Is(err, ErrNotBundle) {
		t.Errorf("a batch opened as one bot: %v", err)
	}
}

func TestReadBatchRefusesWhatIsNotOne(t *testing.T) {
	list := func(body string) entry { return entry{name: BatchManifestName, body: body} }
	many := `"` + strings.Repeat(`a.zip","`, MaxBatchBots) + `a.zip"`
	for name, c := range map[string]struct {
		zip  []byte
		want error
	}{
		"one bot":         {zipOf(t, plain), ErrNotBundle},
		"a newer version": {zipOf(t, list(`{"format":"gorca-bots","version":2,"bots":7}`)), ErrNewer},
		"no bots":         {zipOf(t, list(`{"format":"gorca-bots","version":1,"bots":[]}`)), ErrNotBundle},
		"a missing bot":   {zipOf(t, list(`{"format":"gorca-bots","version":1,"bots":["a.zip"]}`)), ErrNotBundle},
		"a bot twice":     {zipOf(t, list(`{"format":"gorca-bots","version":1,"bots":["a.zip","a.zip"]}`), entry{name: "a.zip"}), ErrNotBundle},
		"a path":          {zipOf(t, list(`{"format":"gorca-bots","version":1,"bots":["../a.zip"]}`), entry{name: "../a.zip"}), ErrNotBundle},
		"too many":        {zipOf(t, list(`{"format":"gorca-bots","version":1,"bots":[`+many+`]}`)), ErrBatchTooLarge},
	} {
		if bots, _, err := ReadBatch(c.zip); !errors.Is(err, c.want) || bots != nil {
			t.Errorf("%s: %v, %d bots", name, err, len(bots))
		}
	}
	// Zipped again under one folder, with a folder that names bots that are not there.
	bots, folders, err := ReadBatch(zipOf(t, entry{name: "x/" + BatchManifestName, body: `{"format":"gorca-bots","version":1,"bots":["a.zip"],"folders":[{"name":"W","bots":[0,9,-1]},{"name":" ","bots":[0]}]}`}, entry{name: "x/a.zip", body: "z"}))
	if err != nil || len(bots) != 1 || len(folders) != 1 || !slices.Equal(folders[0].Bots, []int{0}) {
		t.Errorf("%v %+v %+v", err, bots, folders)
	}
}
