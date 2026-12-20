package orcarpc

// RelaySession is sent only over the desktop-verified local socket. The app's
// account access and refresh tokens never enter the pairing daemon.
type RelaySession struct {
	SessionID      string `json:"sessionId"`
	Stop           bool   `json:"stop,omitempty"`
	ProfileID      string `json:"profileId"`
	CloudProfileID string `json:"cloudProfileId"`
	UserID         string `json:"userId"`
	OrganizationID string `json:"organizationId"`
	HostID         string `json:"relayHostId"`
	Token          string `json:"relayToken"`
	ExpiresAt      int64  `json:"expiresAt"`
	Version        string `json:"appVersion"`
}

func (g RelaySession) Owner() string {
	return g.UserID + "\x00" + g.CloudProfileID + "\x00" + g.OrganizationID
}
