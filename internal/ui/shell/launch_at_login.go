package shell

import (
	"runtime"

	"github.com/egoist/mygo"
)

// systemLoginStarter is the packaged Linux app's way of starting at login: an XDG autostart entry
// ($XDG_CONFIG_HOME/autostart/<identifier>.desktop) that MyGo writes, reads and removes. It is nil
// elsewhere: macOS and Windows have no such setting here, and a development build must not
// register its throwaway executable.
func systemLoginStarter() (enabled func() bool, set func(bool) error) {
	if runtime.GOOS != "linux" || !mygo.App.IsPackaged() {
		return nil, nil
	}
	return mygo.App.OpenAtLogin, mygo.App.SetOpenAtLogin
}
