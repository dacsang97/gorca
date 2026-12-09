package orcarpc

import "testing"

// The runtime refuses these methods from any paired client, so the app must
// send them over the owner socket even while a WebSocket is connected.
func TestOwnerRestrictedMethodsRouteToOwnerSocket(t *testing.T) {
	for _, method := range []string{
		"gorca.agentHooks.getStatus",
		"gorca.agentHooks.setEnabled",
		"gorca.orchestrationSkill.getStatus",
		"gorca.orchestrationSkill.setInstalled",
		"orcad.control.stop",
	} {
		if !isLocalOwnerOnlyMethod(method) {
			t.Errorf("%s would go over the paired WebSocket, where the runtime refuses it", method)
		}
	}
}
