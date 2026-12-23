package terminalpane

import "errors"

func (c *OrcadTermConn) setDesktopActive(windowActive, focused bool) {
	if c.readOnly {
		return
	}
	c.mu.Lock()
	active := windowActive && focused
	sync := c.remoteViewport && windowActive && (!c.desktopWindowActive || active && !c.desktopActive) &&
		c.canResizePairedViewport() && c.desktopCols > 0
	c.desktopActive, c.desktopWindowActive = active, windowActive
	if !active {
		c.claimOnNextWrite = false
	}
	c.mu.Unlock()
	if sync {
		go c.syncPairedViewport()
	}
}

// Record actual interaction, not VT focus replies or other background writes.
// The input writer sends the claim before the keystroke over the same stream.
func (c *OrcadTermConn) noteDesktopActivity() {
	if c.readOnly {
		return
	}
	c.mu.Lock()
	// Keyboard/text input only arrives while this terminal has focus in an active window.
	c.desktopActive = true
	c.desktopWindowActive = true
	mismatch := c.desktopCols > 0 && c.desktopRows > 0 && c.lastCols > 0 && c.lastRows > 0 &&
		(c.desktopCols != c.lastCols || c.desktopRows != c.lastRows)
	if c.remoteViewport {
		c.claimOnNextWrite = c.desktopFitMode != "desktop-fit" || mismatch
	} else {
		c.claimOnNextWrite = c.desktopFitMode == "remote-desktop-fit"
	}
	c.mu.Unlock()
}

// The host sends its mobile fit and driver events separately from the snapshot.
// Until both arrive, an automatic desktop claim could steal a phone's viewport.
// c.mu must be held.
func (c *OrcadTermConn) canResizePairedViewport() bool {
	return c.viewportReady && c.seenViewportFit && c.seenViewportDriver && !c.mobileFit && c.mobileDriverID == ""
}

func (c *OrcadTermConn) syncPairedViewport() {
	_ = c.updatePairedViewport(0, 0)
}

// A layout callback supplies a new measurement. On show or stream recovery,
// reuse the last measurement instead of waiting for another window resize.
func (c *OrcadTermConn) updatePairedViewport(cols, rows int) error {
	c.viewportMu.Lock()
	defer c.viewportMu.Unlock()
	c.mu.Lock()
	measured := cols > 0 && rows > 0
	var changed bool
	if measured {
		changed = cols != c.desktopCols || rows != c.desktopRows
		c.desktopCols, c.desktopRows = cols, rows
	} else {
		cols, rows = c.desktopCols, c.desktopRows
		changed = cols != c.lastCols || rows != c.lastRows
	}
	ready := !c.closed && c.canResizePairedViewport() && cols > 0 && rows > 0
	claim := c.desktopActive && (!measured || changed)
	passive := changed && (c.desktopFitMode == "desktop-fit" && c.desktopWindowActive ||
		c.desktopFitMode == "remote-desktop-fit" && measured)
	notify := c.mobileStateNotifyLocked()
	c.mu.Unlock()
	if measured && changed {
		notify()
	}
	if !ready || c.sender == nil {
		return nil
	}
	if claim {
		return c.sender.SendClaimViewport(c.streamID.Load(), cols, rows)
	}
	if passive {
		// A visible sibling must refit after a split even without keyboard
		// focus. Passive resize also registers mirror dimensions on Electron.
		return c.sender.SendResize(c.streamID.Load(), cols, rows)
	}
	return nil
}

func (c *OrcadTermConn) claimActiveDesktop() {
	_ = c.claimDesktopViewport(true)
}

// Explicit reclaim is sent only after the host releases any phone hold.
// Serialize claims with layout so delayed focus can't overwrite a newer grid.
func (c *OrcadTermConn) claimDesktopViewport(requireActive bool) error {
	if c.readOnly {
		return nil
	}
	c.viewportMu.Lock()
	defer c.viewportMu.Unlock()
	c.mu.Lock()
	cols, rows := c.desktopCols, c.desktopRows
	closed := c.closed
	canResize := c.canResizePairedViewport()
	if !c.remoteViewport {
		canResize = c.viewportReady && !c.mobileFit && c.mobileDriverID == ""
	}
	allowed := !requireActive || (c.desktopActive && canResize && cols > 0 && rows > 0)
	c.mu.Unlock()
	if !allowed {
		return nil
	}
	if closed || c.sender == nil {
		return errors.New("terminal is not connected")
	}
	if cols <= 0 || rows <= 0 {
		return errors.New("terminal viewport has not been measured")
	}
	return c.sender.SendClaimViewport(c.streamID.Load(), cols, rows)
}
