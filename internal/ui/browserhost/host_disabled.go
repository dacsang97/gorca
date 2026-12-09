//go:build mygo_nowebview

package browserhost

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
)

type Manager struct{}

func NewManager(_ func() *mygo.Window, _ func()) *Manager {
	return &Manager{}
}

func (m *Manager) Adapter() shell.BrowserAdapter {
	return shell.BrowserAdapter{}
}

func (m *Manager) StartLocalBridge(_ context.Context, _ func(context.Context) (*orcarpc.LocalClient, error)) {
}

func (m *Manager) Shutdown() {}
