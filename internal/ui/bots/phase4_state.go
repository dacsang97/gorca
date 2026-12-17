package bots

import "encoding/json"

// Phase 4 shared UI types: who-can-ask members and pending requests, local share links and the
// prepared share candidate, and bot create/connect offer cards.

type BotMember struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	WorkspaceID string `json:"workspaceId,omitempty"`
}

func MembersFromRecord(v any) []BotMember {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	var out []BotMember
	_ = json.Unmarshal(b, &out)
	return out
}

type AccessRequester struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Handle    string `json:"handle"`
	Detail    string `json:"detail"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// AccessRequest is one ConnectorAccessRequest waiting on the owner.
type AccessRequest struct {
	RequestID     string          `json:"requestId"`
	BotID         string          `json:"botId"`
	Source        string          `json:"source"`
	WorkspaceID   string          `json:"workspaceId"`
	WorkspaceName string          `json:"workspaceName"`
	Requester     AccessRequester `json:"requester"`
	CreatedAt     int64           `json:"createdAt"`
	ExpiresAt     int64           `json:"expiresAt"`
	ReviewToken   string          `json:"reviewToken,omitempty"`
}

func (r AccessRequest) DisplayName() string {
	if r.Requester.Name != "" {
		return r.Requester.Name
	}
	if r.Requester.Handle != "" {
		return r.Requester.Handle
	}
	return r.Requester.ID
}

func AccessRequestsFrom(out map[string]any) []AccessRequest {
	if out == nil {
		return nil
	}
	raw, _ := out["value"]
	b, _ := json.Marshal(raw)
	var list []AccessRequest
	_ = json.Unmarshal(b, &list)
	if list == nil {
		list = []AccessRequest{}
	}
	return list
}

// OwnedShare is one live local share link (BotOwnedShare shape plus the local botId).
type OwnedShare struct {
	ID                string `json:"id"`
	BotID             string `json:"botId"`
	URL               string `json:"url"`
	PackageID         string `json:"packageId"`
	Name              string `json:"name"`
	CreatedAt         string `json:"createdAt"`
	Canonical         bool   `json:"canonical"`
	PinnedVersionID   string `json:"pinnedVersionId,omitempty"`
	DisplayName       string `json:"displayName,omitempty"`
	PinnedPublishedAt string `json:"pinnedPublishedAt,omitempty"`
	PinnedDigest      string `json:"pinnedDigest,omitempty"`
}

func SharesFrom(out map[string]any) []OwnedShare {
	if out == nil {
		return []OwnedShare{}
	}
	b, _ := json.Marshal(out["value"])
	var list []OwnedShare
	_ = json.Unmarshal(b, &list)
	if list == nil {
		list = []OwnedShare{}
	}
	return list
}

func SharesForBot(all []OwnedShare, botID string) []OwnedShare {
	out := make([]OwnedShare, 0)
	for _, sh := range all {
		if sh.BotID == botID {
			out = append(out, sh)
		}
	}
	return out
}

type ShareFlag struct {
	Where string `json:"where"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
}

type ShareLeftOut struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Why  string `json:"why"`
	From string `json:"from,omitempty"`
}

type ShareCandidateTool struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type ShareCandidateBot struct {
	Purpose   string               `json:"purpose"`
	SetupNote string               `json:"setupNote,omitempty"`
	Tools     []ShareCandidateTool `json:"tools"`
}

type ShareAvailableSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ShareAvailableMemory struct {
	Topic string `json:"topic"`
	Lines int    `json:"lines"`
}

type ShareAvailable struct {
	SoulLines int                    `json:"soulLines"`
	Skills    []ShareAvailableSkill  `json:"skills"`
	Memory    []ShareAvailableMemory `json:"memory"`
}

type ShareCandidate struct {
	CandidateID string            `json:"candidateId"`
	BotDigest   string            `json:"botDigest"`
	Blocked     bool              `json:"blocked"`
	Bot         ShareCandidateBot `json:"bot"`
	LeftOut     []ShareLeftOut    `json:"leftOut"`
	NotIncluded []string          `json:"notIncluded"`
	Rewritten   []string          `json:"rewritten"`
	Available   ShareAvailable    `json:"available"`
	Flags       []ShareFlag       `json:"flags"`
}

func ShareCandidateFrom(out map[string]any) *ShareCandidate {
	if out == nil {
		return nil
	}
	raw, ok := out["candidate"]
	if !ok || raw == nil {
		return nil
	}
	b, _ := json.Marshal(raw)
	var c ShareCandidate
	if json.Unmarshal(b, &c) != nil || c.CandidateID == "" {
		return nil
	}
	return &c
}

// BotOffer is one open create or connector card for a bot (bots.offer.list).
type BotOffer struct {
	OfferID   string         `json:"offerId"`
	BotID     string         `json:"botId"`
	Kind      string         `json:"kind"`
	Status    string         `json:"status"`
	Proposal  map[string]any `json:"proposal"`
	OfferedAt int64          `json:"offeredAt"`
}

func (o BotOffer) prop(key string) string {
	v, _ := o.Proposal[key].(string)
	return v
}

func (o BotOffer) Name() string    { return o.prop("name") }
func (o BotOffer) Purpose() string { return o.prop("purpose") }
func (o BotOffer) Agent() string   { return o.prop("agent") }
func (o BotOffer) Source() string  { return o.prop("source") }

func OffersFrom(out map[string]any) []BotOffer {
	if out == nil {
		return []BotOffer{}
	}
	b, _ := json.Marshal(out["offers"])
	var list []BotOffer
	_ = json.Unmarshal(b, &list)
	if list == nil {
		list = []BotOffer{}
	}
	return list
}

func (s *State) PendingAccessRequest() *AccessRequest {
	if s == nil || s.AccessConfirmID == "" {
		return nil
	}
	for i := range s.AccessRequests {
		if s.AccessRequests[i].RequestID == s.AccessConfirmID {
			return &s.AccessRequests[i]
		}
	}
	return nil
}

func (s *State) AccessRequestsForBot(botID string) []AccessRequest {
	out := make([]AccessRequest, 0)
	for _, r := range s.AccessRequests {
		if r.BotID == botID {
			out = append(out, r)
		}
	}
	return out
}
