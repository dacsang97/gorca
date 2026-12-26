package orcadserver

// The bot tools front keeps its address: an agent is told its tools' addresses once, when it
// starts, and outlives gorcad. A front that came back on another port, or with other keys, would
// leave a running turn without its tools.

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

const botToolFrontFile = "bot-tools-front.json"

// savedToolFront is the front as botToolFrontFile keeps it, in gorcad's own folder and readable
// by its user only. A key opens one bot's tool and holds no sign-in.
type savedToolFront struct {
	Address string                   `json:"address"`
	Keys    map[string]savedToolPair `json:"keys"`
}

type savedToolPair struct {
	BotID string `json:"botId"`
	Name  string `json:"name"`
}

func (st *botToolsState) readSavedFront() (savedToolFront, bool) {
	var saved savedToolFront
	if st.saved == "" {
		return saved, false
	}
	raw, err := os.ReadFile(st.saved)
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return savedToolFront{}, false
	}
	host, _, err := net.SplitHostPort(saved.Address)
	return saved, err == nil && host == "127.0.0.1"
}

// listenFrontLocked listens on the address the front had, with its keys, or on a new one when it
// has none or lost it. The old keys then go: whatever took the port may have been sent them.
func (st *botToolsState) listenFrontLocked() (net.Listener, error) {
	if saved, ok := st.readSavedFront(); ok {
		if ln, err := net.Listen("tcp", saved.Address); err == nil {
			for key, tool := range saved.Keys {
				id := tool.BotID + "\x00" + tool.Name
				if key == "" || st.keyOf[id] != "" {
					continue
				}
				st.keyOf[id], st.keys[key] = key, botToolKey{tool.BotID, tool.Name}
			}
			return ln, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

// saveFrontLocked keeps the front's address and keys. A front that can't be kept still works
// until gorcad stops.
func (st *botToolsState) saveFrontLocked() {
	if st.saved == "" || st.front == "" {
		return
	}
	saved := savedToolFront{Address: strings.TrimPrefix(st.front, "http://"), Keys: map[string]savedToolPair{}}
	for key, tool := range st.keys {
		saved.Keys[key] = savedToolPair{tool.botID, tool.name}
	}
	raw, _ := json.Marshal(saved)
	_ = orcad.WritePrivateFileAtomic(st.saved, raw)
}

// restoreBotToolsFront opens the front again when agents were given its address, before anything
// else asks for it: one of them may be in the middle of a turn.
func (s *runtimeServer) restoreBotToolsFront() {
	st := s.botToolsState()
	if saved, ok := st.readSavedFront(); ok && len(saved.Keys) > 0 {
		_, _ = st.ensureFront(s)
	}
}

func (st *botToolsState) beginCall() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.updating {
		return false
	}
	st.calls++
	return true
}

func (st *botToolsState) endCall() {
	st.mu.Lock()
	st.calls--
	st.mu.Unlock()
}

// pipesOf counts the command tools gorcad runs for a bot's agents now. They end with gorcad.
func (st *botToolsState) pipesOf(botID string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := 0
	for id, running := range st.pipeCount {
		if strings.HasPrefix(id, botID+"\x00") {
			n += running
		}
	}
	return n
}

// holdForUpdate refuses new tool calls until release(false), or says that one is in progress.
func (st *botToolsState) holdForUpdate() (release func(committed bool), waitingFor string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.calls > 0 {
		return nil, "a bot is waiting for one of its tools to answer"
	}
	st.updating = true
	return func(committed bool) {
		if committed {
			return
		}
		st.mu.Lock()
		st.updating = false
		st.mu.Unlock()
	}, ""
}

func refuseToolDuringUpdate(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, "GOrca is restarting for an update. Try this tool again in a few seconds.", http.StatusServiceUnavailable)
}
