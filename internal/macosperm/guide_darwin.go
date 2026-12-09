//go:build darwin

package macosperm

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type (
	cgPoint struct{ X, Y float64 }
	cgSize  struct{ W, H float64 }
	cgRect  struct {
		Origin cgPoint
		Size   cgSize
	}
	nsEdgeInsets struct{ Top, Left, Bottom, Right float64 }
)

const (
	nsWindowStyleMaskBorderless         uint64  = 0
	nsWindowStyleMaskNonactivatingPanel uint64  = 1 << 7
	nsBackingStoreBuffered              uint64  = 2
	nsFloatingWindowLevel               int64   = 3
	nsCollectionCanJoinAllSpaces        uint64  = 1 << 0
	nsCollectionFullScreenAuxiliary     uint64  = 1 << 8
	nsAppActivationPolicyAccessory      int64   = 1
	nsImageScaleProportionallyUpOrDown  uint64  = 0
	nsTextAlignmentCenter               int64   = 1
	nsUserInterfaceLayoutVertical       int64   = 1
	nsLayoutAttributeCenterX            int64   = 9
	nsDragOperationCopy                 uint64  = 1
	nsDragOperationLink                 uint64  = 2
	nsDragOperationGeneric              uint64  = 4
	nsFontWeightRegular                 float64 = 0.0
	nsFontWeightMedium                  float64 = 0.23
	nsFontWeightSemibold                float64 = 0.30
	nsFontWeightBold                    float64 = 0.40
	guideWidth                          float64 = 340
	guideAuroraHeight                   float64 = 96
	guideIconSize                       float64 = 48
	guideTileSize                       float64 = 76
	guideLifetime                               = 10 * time.Minute
)

var (
	guideAppMu  sync.Mutex
	activeGuide *floatingGuide
)

type floatingGuide struct {
	targetPath   string
	hostName     string
	hostIcon     objc.ID
	fileURL      objc.ID
	actions      objc.ID
	panel        objc.ID
	card         objc.ID
	iconView     objc.ID
	stepLabel    objc.ID
	titleLabel   objc.ID
	bodyLabel    objc.ID
	reasonLabel  objc.ID
	captionLabel objc.ID
	remaining    Step
	current      Step
	total        int
	completed    int
	advancing    bool
	droppedAt    time.Time
	deadline     time.Time
	done         chan struct{}
}

// RunGuide runs the floating drag-to-grant macOS permission guide until granted or dismissed.
func RunGuide(targetPath string, steps Step) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	lockFile, ok := acquireGuideLock()
	if !ok {
		return 0
	}
	defer func() {
		_ = lockFile.Close()
		_ = os.Remove(lockFile.Name())
	}()

	if strings.TrimSpace(targetPath) == "" {
		return 1
	}
	if steps == 0 {
		st := ProbeTarget(targetPath)
		steps = st.MissingSteps()
		if steps == 0 {
			steps = StepAccessibility | StepScreenRecording
		}
	}

	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return 1
	}
	_, _ = purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_GLOBAL|purego.RTLD_LAZY)

	g := &floatingGuide{
		targetPath: targetPath,
		hostName:   filepath.Base(targetPath),
		remaining:  steps,
		deadline:   time.Now().Add(guideLifetime),
		done:       make(chan struct{}),
	}
	if steps&StepAccessibility != 0 {
		g.total++
	}
	if steps&StepScreenRecording != 0 {
		g.total++
	}
	guideAppMu.Lock()
	activeGuide = g
	guideAppMu.Unlock()

	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	nsApp.Send(objc.RegisterName("setActivationPolicy:"), nsAppActivationPolicyAccessory)

	g.buildUI()
	g.beginStep()
	g.panel.Send(objc.RegisterName("center"))
	g.panel.Send(objc.RegisterName("orderFrontRegardless"))

	// Poll in background and dispatch UI updates onto the main runloop.
	go g.pollLoop()

	nsApp.Send(objc.RegisterName("run"))
	return 0
}

func acquireGuideLock() (*os.File, bool) {
	lockPath := filepath.Join(os.TempDir(), "gorca-permission-guide.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return f, true
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func nsColorRGBA(r, g, b, a float64) objc.ID {
	return objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("colorWithRed:green:blue:alpha:"), r, g, b, a)
}

func nsColorGray(w float64) objc.ID {
	return objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("colorWithWhite:alpha:"), w, float64(1))
}

func cgColor(nsCol objc.ID) objc.ID {
	return nsCol.Send(objc.RegisterName("CGColor"))
}

func nsArray(items ...objc.ID) objc.ID {
	arr := objc.ID(objc.GetClass("NSMutableArray")).Send(objc.RegisterName("arrayWithCapacity:"), uint64(len(items)))
	for _, item := range items {
		if item != 0 {
			arr.Send(objc.RegisterName("addObject:"), item)
		}
	}
	return arr
}

func nsNumberFloat(v float64) objc.ID {
	return objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithDouble:"), v)
}

func macOSMajorVersion() int {
	info := objc.ID(objc.GetClass("NSProcessInfo")).Send(objc.RegisterName("processInfo"))
	verStr := info.Send(objc.RegisterName("operatingSystemVersionString"))
	if verStr == 0 {
		return 15
	}
	cstr := objc.Send[*byte](verStr, objc.RegisterName("UTF8String"))
	if cstr == nil {
		return 15
	}
	s := goStringFromPtr(cstr)
	// Format: "Version 15.3.1 (Build ...)" or "Version 27.0 ..."
	for _, field := range strings.Fields(s) {
		head, _, _ := strings.Cut(field, ".")
		if n, err := strconv.Atoi(head); err == nil && n >= 10 {
			return n
		}
	}
	return 15
}

func goStringFromPtr(p *byte) string {
	if p == nil {
		return ""
	}
	var out []byte
	for i := uintptr(0); i < 256; i++ {
		b := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if b == 0 {
			break
		}
		out = append(out, b)
	}
	return string(out)
}

func registerGuideClasses() (panelCls, iconCls, btnTargetCls objc.Class) {
	if existing := objc.GetClass("GorcaGuidePanel"); existing != 0 {
		return existing, objc.GetClass("GorcaGuideDragIcon"), objc.GetClass("GorcaGuideActions")
	}

	// The guide must never take keyboard focus: a non-activating panel that becomes
	// key steals keystrokes from System Settings' password / Touch ID prompt.
	// Clicks and drags still work through acceptsFirstMouse.
	panelCls, _ = objc.RegisterClass("GorcaGuidePanel", objc.GetClass("NSPanel"), nil, nil, []objc.MethodDef{
		{
			Cmd: objc.RegisterName("canBecomeKeyWindow"),
			Fn:  func(objc.ID, objc.SEL) bool { return false },
		},
	})

	dragProto := objc.GetProtocol("NSDraggingSource")
	var protos []*objc.Protocol
	if dragProto != nil {
		protos = []*objc.Protocol{dragProto}
	}
	iconCls, _ = objc.RegisterClass("GorcaGuideDragIcon", objc.GetClass("NSImageView"), protos, nil, []objc.MethodDef{
		{
			Cmd: objc.RegisterName("acceptsFirstMouse:"),
			Fn:  func(objc.ID, objc.SEL, objc.ID) bool { return true },
		},
		{
			Cmd: objc.RegisterName("resetCursorRects"),
			Fn: func(self objc.ID, _ objc.SEL) {
				bounds := objc.Send[cgRect](self, objc.RegisterName("bounds"))
				cursor := objc.ID(objc.GetClass("NSCursor")).Send(objc.RegisterName("openHandCursor"))
				self.Send(objc.RegisterName("addCursorRect:cursor:"), bounds, cursor)
			},
		},
		{
			Cmd: objc.RegisterName("draggingSession:sourceOperationMaskForDraggingContext:"),
			Fn: func(objc.ID, objc.SEL, objc.ID, int64) uint64 {
				return nsDragOperationCopy | nsDragOperationLink | nsDragOperationGeneric
			},
		},
		{
			Cmd: objc.RegisterName("mouseDown:"),
			Fn: func(self objc.ID, _ objc.SEL, event objc.ID) {
				guideAppMu.Lock()
				g := activeGuide
				guideAppMu.Unlock()
				if g == nil || g.fileURL == 0 {
					return
				}
				item := objc.ID(objc.GetClass("NSDraggingItem")).Send(objc.RegisterName("alloc")).
					Send(objc.RegisterName("initWithPasteboardWriter:"), g.fileURL)
				bounds := objc.Send[cgRect](self, objc.RegisterName("bounds"))
				img := self.Send(objc.RegisterName("image"))
				item.Send(objc.RegisterName("setDraggingFrame:contents:"), bounds, img)
				self.Send(objc.RegisterName("beginDraggingSessionWithItems:event:source:"), nsArray(item), event, self)
			},
		},
		{
			Cmd: objc.RegisterName("draggingSession:endedAtPoint:operation:"),
			Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ cgPoint, op uint64) {
				if op == 0 {
					return
				}
				guideAppMu.Lock()
				g := activeGuide
				guideAppMu.Unlock()
				if g != nil {
					g.showDropped()
				}
			},
		},
	})

	btnTargetCls, _ = objc.RegisterClass("GorcaGuideActions", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{
			Cmd: objc.RegisterName("onDismiss:"),
			Fn: func(objc.ID, objc.SEL, objc.ID) {
				guideAppMu.Lock()
				g := activeGuide
				guideAppMu.Unlock()
				if g != nil {
					g.finish()
				}
			},
		},
		{
			Cmd: objc.RegisterName("onReveal:"),
			Fn: func(objc.ID, objc.SEL, objc.ID) {
				guideAppMu.Lock()
				g := activeGuide
				guideAppMu.Unlock()
				if g != nil {
					_ = RevealInFinder(g.targetPath)
				}
			},
		},
	})

	return panelCls, iconCls, btnTargetCls
}

func (g *floatingGuide) loadBrandIcon() objc.ID {
	if len(icons.BrandLogoPNG) > 0 {
		data := objc.ID(objc.GetClass("NSData")).Send(
			objc.RegisterName("dataWithBytes:length:"),
			unsafe.Pointer(&icons.BrandLogoPNG[0]),
			uint64(len(icons.BrandLogoPNG)),
		)
		if data != 0 {
			img := objc.ID(objc.GetClass("NSImage")).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithData:"), data)
			if img != 0 {
				return img
			}
		}
	}
	ws := objc.ID(objc.GetClass("NSWorkspace")).Send(objc.RegisterName("sharedWorkspace"))
	return ws.Send(objc.RegisterName("iconForFile:"), nsString(g.targetPath))
}

func (g *floatingGuide) buildUI() {
	panelCls, iconCls, actionsCls := registerGuideClasses()
	actions := objc.ID(actionsCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	g.actions = actions

	g.fileURL = objc.ID(objc.GetClass("NSURL")).Send(objc.RegisterName("fileURLWithPath:"), nsString(g.targetPath))
	g.hostIcon = g.loadBrandIcon()

	g.panel = objc.ID(panelCls).Send(objc.RegisterName("alloc")).Send(
		objc.RegisterName("initWithContentRect:styleMask:backing:defer:"),
		cgRect{Origin: cgPoint{0, 0}, Size: cgSize{guideWidth, 340}},
		nsWindowStyleMaskBorderless|nsWindowStyleMaskNonactivatingPanel,
		nsBackingStoreBuffered,
		false,
	)
	g.panel.Send(objc.RegisterName("setLevel:"), nsFloatingWindowLevel)
	g.panel.Send(objc.RegisterName("setOpaque:"), false)
	g.panel.Send(objc.RegisterName("setBackgroundColor:"), objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("clearColor")))
	g.panel.Send(objc.RegisterName("setHasShadow:"), true)
	darkAppearance := objc.ID(objc.GetClass("NSAppearance")).Send(objc.RegisterName("appearanceNamed:"), nsString("NSAppearanceNameDarkAqua"))
	g.panel.Send(objc.RegisterName("setAppearance:"), darkAppearance)
	g.panel.Send(objc.RegisterName("setMovableByWindowBackground:"), true)
	g.panel.Send(objc.RegisterName("setHidesOnDeactivate:"), false)
	g.panel.Send(objc.RegisterName("setCollectionBehavior:"), nsCollectionCanJoinAllSpaces|nsCollectionFullScreenAuxiliary)

	// Card container with rounded corners & subtle border
	g.card = objc.ID(objc.GetClass("NSView")).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	g.card.Send(objc.RegisterName("setWantsLayer:"), true)
	cardLayer := g.card.Send(objc.RegisterName("layer"))
	cardLayer.Send(objc.RegisterName("setBackgroundColor:"), cgColor(nsColorRGBA(0.06, 0.065, 0.08, 1)))
	cardLayer.Send(objc.RegisterName("setCornerRadius:"), float64(14))
	cardLayer.Send(objc.RegisterName("setMasksToBounds:"), true)
	cardLayer.Send(objc.RegisterName("setBorderWidth:"), float64(1))
	cardLayer.Send(objc.RegisterName("setBorderColor:"), cgColor(nsColorGray(0.18)))
	g.panel.Send(objc.RegisterName("setContentView:"), g.card)

	// Subtle Aurora gradient glow at the bottom of the card
	aurora := objc.ID(objc.GetClass("NSView")).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithFrame:"), cgRect{Size: cgSize{guideWidth, guideAuroraHeight}})
	aurora.Send(objc.RegisterName("setWantsLayer:"), true)
	aurora.Send(objc.RegisterName("setTranslatesAutoresizingMaskIntoConstraints:"), false)
	grad := objc.ID(objc.GetClass("CAGradientLayer")).Send(objc.RegisterName("layer"))
	grad.Send(objc.RegisterName("setFrame:"), cgRect{Size: cgSize{guideWidth, guideAuroraHeight}})
	grad.Send(objc.RegisterName("setOpacity:"), float32(0.45))
	grad.Send(objc.RegisterName("setStartPoint:"), cgPoint{0, 0.5})
	grad.Send(objc.RegisterName("setEndPoint:"), cgPoint{1, 0.5})
	grad.Send(objc.RegisterName("setColors:"), nsArray(
		cgColor(nsColorRGBA(1.00, 0.13, 0.30, 1)),
		cgColor(nsColorRGBA(0.93, 0.20, 0.85, 1)),
		cgColor(nsColorRGBA(0.52, 0.27, 1.00, 1)),
		cgColor(nsColorRGBA(0.20, 0.42, 1.00, 1)),
		cgColor(nsColorRGBA(0.35, 0.70, 1.00, 1)),
	))
	mask := objc.ID(objc.GetClass("CAGradientLayer")).Send(objc.RegisterName("layer"))
	mask.Send(objc.RegisterName("setFrame:"), cgRect{Size: cgSize{guideWidth, guideAuroraHeight}})
	mask.Send(objc.RegisterName("setStartPoint:"), cgPoint{0.5, 0})
	mask.Send(objc.RegisterName("setEndPoint:"), cgPoint{0.5, 1})
	mask.Send(objc.RegisterName("setColors:"), nsArray(
		cgColor(nsColorRGBA(1, 1, 1, 0.85)),
		cgColor(nsColorRGBA(1, 1, 1, 0)),
	))
	grad.Send(objc.RegisterName("setMask:"), mask)
	aurora.Send(objc.RegisterName("layer")).Send(objc.RegisterName("addSublayer:"), grad)

	ws := objc.ID(objc.GetClass("NSWorkspace")).Send(objc.RegisterName("sharedWorkspace"))
	reduceMotion := objc.Send[bool](ws, objc.RegisterName("accessibilityDisplayShouldReduceMotion"))
	if !reduceMotion {
		drift := objc.ID(objc.GetClass("CABasicAnimation")).Send(objc.RegisterName("animationWithKeyPath:"), nsString("locations"))
		drift.Send(objc.RegisterName("setFromValue:"), nsArray(nsNumberFloat(0), nsNumberFloat(0.25), nsNumberFloat(0.5), nsNumberFloat(0.75), nsNumberFloat(1)))
		drift.Send(objc.RegisterName("setToValue:"), nsArray(nsNumberFloat(0), nsNumberFloat(0.32), nsNumberFloat(0.58), nsNumberFloat(0.8), nsNumberFloat(1)))
		drift.Send(objc.RegisterName("setDuration:"), float64(6))
		drift.Send(objc.RegisterName("setAutoreverses:"), true)
		drift.Send(objc.RegisterName("setRepeatCount:"), float32(1e9))
		grad.Send(objc.RegisterName("addAnimation:forKey:"), drift, nsString("drift"))
	}
	g.card.Send(objc.RegisterName("addSubview:"), aurora)
	activateConstraints(
		anchorEqual(aurora, "leadingAnchor", g.card, "leadingAnchor"),
		anchorEqual(aurora, "trailingAnchor", g.card, "trailingAnchor"),
		anchorEqual(aurora, "bottomAnchor", g.card, "bottomAnchor"),
		anchorConst(aurora, "heightAnchor", guideAuroraHeight),
	)

	// Draggable icon tile
	g.iconView = objc.ID(iconCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	g.iconView.Send(objc.RegisterName("setImage:"), g.hostIcon)
	g.iconView.Send(objc.RegisterName("setImageScaling:"), nsImageScaleProportionallyUpOrDown)
	g.iconView.Send(objc.RegisterName("setTranslatesAutoresizingMaskIntoConstraints:"), false)
	activateConstraints(
		anchorConst(g.iconView, "widthAnchor", guideIconSize),
		anchorConst(g.iconView, "heightAnchor", guideIconSize),
	)

	tile := objc.ID(objc.GetClass("NSView")).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	tile.Send(objc.RegisterName("setWantsLayer:"), true)
	tileLayer := tile.Send(objc.RegisterName("layer"))
	tileLayer.Send(objc.RegisterName("setBackgroundColor:"), cgColor(nsColorRGBA(0.08, 0.09, 0.11, 1)))
	tileLayer.Send(objc.RegisterName("setCornerRadius:"), float64(18))
	tileLayer.Send(objc.RegisterName("setBorderWidth:"), float64(1.5))
	tileLayer.Send(objc.RegisterName("setBorderColor:"), cgColor(nsColorGray(0.78)))
	tile.Send(objc.RegisterName("addSubview:"), g.iconView)
	activateConstraints(
		anchorConst(tile, "widthAnchor", guideTileSize),
		anchorConst(tile, "heightAnchor", guideTileSize),
		anchorEqual(g.iconView, "centerXAnchor", tile, "centerXAnchor"),
		anchorEqual(g.iconView, "centerYAnchor", tile, "centerYAnchor"),
	)

	// Labels
	g.captionLabel = makeLabel("Drag "+g.hostName, monoFont(10.5, nsFontWeightRegular), nsColorGray(0.56), false)
	g.stepLabel = makeLabel("", monoFont(10.5, nsFontWeightMedium), nsColorGray(0.56), false)
	g.titleLabel = makeLabel("", sysFont(21, nsFontWeightBold), nsColorGray(1), true)
	g.bodyLabel = makeLabel("", sysFont(13, nsFontWeightMedium), nsColorGray(0.86), true)
	g.reasonLabel = makeLabel("", sysFont(11.5, nsFontWeightRegular), nsColorGray(0.56), true)

	// Action buttons row
	revealBtn := makeGuideButton("Reveal in Finder", actions, objc.RegisterName("onReveal:"), 128, false)
	closeBtn := makeGuideButton("Not Now", actions, objc.RegisterName("onDismiss:"), 96, true)
	btnRow := objc.ID(objc.GetClass("NSStackView")).Send(objc.RegisterName("stackViewWithViews:"), nsArray(revealBtn, closeBtn))
	btnRow.Send(objc.RegisterName("setSpacing:"), float64(8))

	stack := objc.ID(objc.GetClass("NSStackView")).Send(objc.RegisterName("stackViewWithViews:"), nsArray(
		tile, g.captionLabel, g.stepLabel, g.titleLabel, g.bodyLabel, g.reasonLabel, btnRow,
	))
	stack.Send(objc.RegisterName("setOrientation:"), nsUserInterfaceLayoutVertical)
	stack.Send(objc.RegisterName("setAlignment:"), nsLayoutAttributeCenterX)
	stack.Send(objc.RegisterName("setSpacing:"), float64(8))
	stack.Send(objc.RegisterName("setEdgeInsets:"), nsEdgeInsets{Top: 28, Left: 26, Bottom: 42, Right: 26})
	stack.Send(objc.RegisterName("setCustomSpacing:afterView:"), float64(18), g.captionLabel)
	stack.Send(objc.RegisterName("setCustomSpacing:afterView:"), float64(6), g.stepLabel)
	stack.Send(objc.RegisterName("setCustomSpacing:afterView:"), float64(10), g.titleLabel)
	stack.Send(objc.RegisterName("setCustomSpacing:afterView:"), float64(6), g.bodyLabel)
	stack.Send(objc.RegisterName("setCustomSpacing:afterView:"), float64(24), g.reasonLabel)
	stack.Send(objc.RegisterName("setTranslatesAutoresizingMaskIntoConstraints:"), false)
	g.card.Send(objc.RegisterName("addSubview:"), stack)
	activateConstraints(
		anchorEqual(stack, "leadingAnchor", g.card, "leadingAnchor"),
		anchorEqual(stack, "trailingAnchor", g.card, "trailingAnchor"),
		anchorEqual(stack, "topAnchor", g.card, "topAnchor"),
		anchorEqual(stack, "bottomAnchor", g.card, "bottomAnchor"),
		anchorConst(stack, "widthAnchor", guideWidth),
	)
}

func makeLabel(text string, font, color objc.ID, wrap bool) objc.ID {
	sel := "labelWithString:"
	if wrap {
		sel = "wrappingLabelWithString:"
	}
	lbl := objc.ID(objc.GetClass("NSTextField")).Send(objc.RegisterName(sel), nsString(text))
	lbl.Send(objc.RegisterName("setFont:"), font)
	lbl.Send(objc.RegisterName("setTextColor:"), color)
	if wrap {
		lbl.Send(objc.RegisterName("setAlignment:"), nsTextAlignmentCenter)
		lbl.Send(objc.RegisterName("setPreferredMaxLayoutWidth:"), guideWidth-52)
	}
	return lbl
}

func makeGuideButton(title string, target objc.ID, action objc.SEL, width float64, primary bool) objc.ID {
	btn := objc.ID(objc.GetClass("NSButton")).Send(objc.RegisterName("buttonWithTitle:target:action:"), nsString(title), target, action)
	btn.Send(objc.RegisterName("setBordered:"), false)
	btn.Send(objc.RegisterName("setWantsLayer:"), true)
	layer := btn.Send(objc.RegisterName("layer"))
	if primary {
		layer.Send(objc.RegisterName("setBackgroundColor:"), cgColor(nsColorRGBA(0.05, 0.05, 0.06, 0.92)))
		layer.Send(objc.RegisterName("setBorderColor:"), cgColor(nsColorGray(0.45)))
	} else {
		layer.Send(objc.RegisterName("setBackgroundColor:"), cgColor(nsColorRGBA(1, 1, 1, 0.06)))
		layer.Send(objc.RegisterName("setBorderColor:"), cgColor(nsColorGray(0.28)))
	}
	layer.Send(objc.RegisterName("setBorderWidth:"), float64(1))
	layer.Send(objc.RegisterName("setCornerRadius:"), float64(8))
	btn.Send(objc.RegisterName("setFont:"), sysFont(12.5, nsFontWeightSemibold))
	btn.Send(objc.RegisterName("setContentTintColor:"), nsColorGray(0.95))
	btn.Send(objc.RegisterName("setTranslatesAutoresizingMaskIntoConstraints:"), false)
	activateConstraints(
		anchorConst(btn, "widthAnchor", width),
		anchorConst(btn, "heightAnchor", 32),
	)
	return btn
}

func sysFont(size, weight float64) objc.ID {
	return objc.ID(objc.GetClass("NSFont")).Send(objc.RegisterName("systemFontOfSize:weight:"), size, weight)
}

func monoFont(size, weight float64) objc.ID {
	return objc.ID(objc.GetClass("NSFont")).Send(objc.RegisterName("monospacedSystemFontOfSize:weight:"), size, weight)
}

func anchorEqual(a objc.ID, anchorA string, b objc.ID, anchorB string) objc.ID {
	return a.Send(objc.RegisterName(anchorA)).Send(objc.RegisterName("constraintEqualToAnchor:"), b.Send(objc.RegisterName(anchorB)))
}

func anchorConst(a objc.ID, anchor string, val float64) objc.ID {
	return a.Send(objc.RegisterName(anchor)).Send(objc.RegisterName("constraintEqualToConstant:"), val)
}

func activateConstraints(cs ...objc.ID) {
	objc.ID(objc.GetClass("NSLayoutConstraint")).Send(objc.RegisterName("activateConstraints:"), nsArray(cs...))
}

func (g *floatingGuide) resizePanel() {
	frame := objc.Send[cgRect](g.panel, objc.RegisterName("frame"))
	fit := objc.Send[cgSize](g.card, objc.RegisterName("fittingSize"))
	frame.Origin.Y += frame.Size.H - fit.H
	frame.Size = fit
	g.panel.Send(objc.RegisterName("setFrame:display:"), frame, true)
}

func (g *floatingGuide) beginStep() {
	if g.remaining&StepAccessibility != 0 {
		g.current = StepAccessibility
	} else {
		g.current = StepScreenRecording
	}
	isAcc := g.current == StepAccessibility
	g.stepLabel.Send(objc.RegisterName("setStringValue:"), nsString(fmt.Sprintf("STEP %d OF %d", g.completed+1, g.total)))
	accName := "Accessibility"
	if macOSMajorVersion() >= 27 {
		accName = "Device Control and Data Access"
	}
	if isAcc {
		g.titleLabel.Send(objc.RegisterName("setStringValue:"), nsString("Allow "+accName))
		g.reasonLabel.Send(objc.RegisterName("setStringValue:"), nsString("GOrca terminals & agents need this to control desktop apps."))
	} else {
		g.titleLabel.Send(objc.RegisterName("setStringValue:"), nsString("Allow Screen Recording"))
		g.reasonLabel.Send(objc.RegisterName("setStringValue:"), nsString("GOrca terminals & agents need this to capture screenshots."))
	}
	g.reasonLabel.Send(objc.RegisterName("setHidden:"), false)
	g.bodyLabel.Send(objc.RegisterName("setStringValue:"), nsString(fmt.Sprintf("Drag %s into the list.", g.hostName)))
	g.iconView.Send(objc.RegisterName("setImage:"), g.hostIcon)
	g.iconView.Send(objc.RegisterName("setContentTintColor:"), objc.ID(0))
	g.captionLabel.Send(objc.RegisterName("setHidden:"), false)
	g.droppedAt = time.Time{}
	g.advancing = false
	g.resizePanel()
	_ = OpenSystemSettingsPane(g.current)
}

func (g *floatingGuide) showDropped() {
	g.droppedAt = time.Now()
	g.captionLabel.Send(objc.RegisterName("setHidden:"), true)
	g.bodyLabel.Send(objc.RegisterName("setStringValue:"), nsString("Confirm with Touch ID or your password."))
	g.resizePanel()
}

func (g *floatingGuide) onGrantedMain() {
	if g.advancing {
		return
	}
	g.advancing = true
	g.captionLabel.Send(objc.RegisterName("setHidden:"), true)
	check := objc.ID(objc.GetClass("NSImage")).Send(
		objc.RegisterName("imageWithSystemSymbolName:accessibilityDescription:"),
		nsString("checkmark.circle.fill"),
		nsString("Granted"),
	)
	if check != 0 {
		cfg := objc.ID(objc.GetClass("NSImageSymbolConfiguration")).Send(
			objc.RegisterName("configurationWithPointSize:weight:"),
			float64(48), nsFontWeightRegular,
		)
		check = check.Send(objc.RegisterName("imageWithSymbolConfiguration:"), cfg)
		g.iconView.Send(objc.RegisterName("setImage:"), check)
		g.iconView.Send(objc.RegisterName("setContentTintColor:"), objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("systemGreenColor")))
	}
	g.bodyLabel.Send(objc.RegisterName("setStringValue:"), nsString("Done."))
	g.resizePanel()

	g.remaining &^= g.current
	g.completed++

	go func() {
		time.Sleep(1200 * time.Millisecond)
		g.runOnMain(func() {
			if g.remaining == 0 {
				g.reasonLabel.Send(objc.RegisterName("setHidden:"), true)
				g.stepLabel.Send(objc.RegisterName("setStringValue:"), nsString(""))
				g.titleLabel.Send(objc.RegisterName("setStringValue:"), nsString("You are all set"))
				g.bodyLabel.Send(objc.RegisterName("setStringValue:"), nsString("GOrca permissions are granted and survive future updates."))
				g.resizePanel()
				go func() {
					time.Sleep(2 * time.Second)
					g.runOnMain(g.finish)
				}()
			} else {
				g.beginStep()
			}
		})
	}()
}

func (g *floatingGuide) runOnMain(fn func()) {
	block := objc.NewBlock(func(objc.Block) {
		fn()
	})
	defer block.Release()
	q := objc.ID(objc.GetClass("NSOperationQueue")).Send(objc.RegisterName("mainQueue"))
	q.Send(objc.RegisterName("addOperationWithBlock:"), block)
}

func (g *floatingGuide) pollLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-g.done:
			return
		case <-ticker.C:
			if time.Now().After(g.deadline) {
				g.runOnMain(g.finish)
				return
			}
			if g.advancing {
				continue
			}
			kind := "accessibility"
			if g.current == StepScreenRecording {
				kind = "screen-recording"
			}
			if probeChild(g.targetPath, kind) {
				g.runOnMain(g.onGrantedMain)
			} else if !g.droppedAt.IsZero() && time.Since(g.droppedAt) > 15*time.Second {
				g.runOnMain(func() {
					g.droppedAt = time.Time{}
					g.captionLabel.Send(objc.RegisterName("setHidden:"), false)
					g.bodyLabel.Send(objc.RegisterName("setStringValue:"), nsString(fmt.Sprintf("Drag %s into the list.", g.hostName)))
					g.resizePanel()
				})
			}
		}
	}
}

func (g *floatingGuide) finish() {
	select {
	case <-g.done:
	default:
		close(g.done)
	}
	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	nsApp.Send(objc.RegisterName("terminate:"), objc.ID(0))
}
