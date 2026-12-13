package browserpane

// Live is what a Browser tab's page shows right now, as its WebView reports
// it: the pane's address bar, title and controls follow it.
type Live struct {
	URL          string
	Title        string
	Loading      bool
	CanGoBack    bool
	CanGoForward bool
	// LoadError is the failure of the page's last load, nil once it loads.
	LoadError *LoadFailure
	// Zoom is the page's zoom factor, 1 at 100%.
	Zoom float64
	// Find is the result of the last search in the page.
	Find FindResult
	// Prompt is the oldest question the page waits on, nil for none.
	Prompt *Prompt
	// Downloads are the page's downloads, newest last, until dismissed.
	Downloads []Download
}

type LoadFailure struct {
	URL         string
	Code        int
	Description string
}

type FindResult struct {
	Matches int
	Active  int
}

type PromptKind uint8

const (
	// PromptAuth asks for a user name and password (HTTP authentication).
	PromptAuth PromptKind = iota + 1
	// PromptPermission asks whether a site may use the camera, microphone,
	// location or notifications.
	PromptPermission
	// PromptCertificate asks whether to trust a certificate the system
	// refused.
	PromptCertificate
	// PromptExternalApp asks whether to open a link of another app, such
	// as mailto:, outside GOrca.
	PromptExternalApp
)

// Prompt is a question a page waits on.
type Prompt struct {
	ID   uint64
	Kind PromptKind
	// Host is the server, Origin the site, URL the link or page in question.
	Host   string
	Origin string
	URL    string
	// Realm and Proxy describe an authentication challenge.
	Realm string
	Proxy bool
	// Permissions are what a site asks to use.
	Permissions []string
	// Detail is the system's reason, as for a refused certificate.
	Detail string
}

// PromptAnswer answers the Prompt of the same ID.
type PromptAnswer struct {
	ID       uint64
	Allow    bool
	Username string
	Password string
}

// Download is one file a page saves on this computer.
type Download struct {
	ID       uint64
	Name     string
	Path     string
	Received int64
	Total    int64 // 0 when unknown
	Done     bool
	Err      string
}

type CommandKind uint8

const (
	CmdBack CommandKind = iota + 1
	CmdForward
	CmdReload
	CmdStop
	CmdZoomIn
	CmdZoomOut
	CmdZoomReset
	CmdDevTools
	// CmdFind searches Text in the page: from the first match, or the
	// next (Backward: previous) when Next is set.
	CmdFind
	CmdStopFind
	// CmdFocusPage gives the page the keyboard, as when a find bar closes.
	CmdFocusPage
	CmdCancelDownload
	CmdDismissDownload
	CmdShowDownload
)

// Command asks a Browser tab's page to act.
type Command struct {
	Kind     CommandKind
	Text     string
	Next     bool
	Backward bool
	// Download names the download of CmdCancelDownload, CmdDismissDownload
	// and CmdShowDownload.
	Download uint64
}

// ZoomSteps are the zoom factors Ctrl/Cmd +/- step through, as Chrome's.
var ZoomSteps = []float64{0.25, 0.33, 0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3, 4, 5}

// NextZoom returns the zoom step after cur, or before it when out.
func NextZoom(cur float64, out bool) float64 {
	if out {
		for i := len(ZoomSteps) - 1; i >= 0; i-- {
			if ZoomSteps[i] < cur-0.001 {
				return ZoomSteps[i]
			}
		}
		return ZoomSteps[0]
	}
	for _, z := range ZoomSteps {
		if z > cur+0.001 {
			return z
		}
	}
	return ZoomSteps[len(ZoomSteps)-1]
}
