package theme

// Size enumerates standard control & typography density tiers across the GOrca UI kit.
type Size int

const (
	SizeMD Size = iota // Default product control height (30 DIPs)
	SizeSM             // Compact toolbar / inline action (24 DIPs)
	SizeLG             // Prominent input / CTA (36 DIPs)
)

// Shape scale — strict one-system geometry (nested radius = outer radius - padding).
const (
	RadiusXS    float32 = 4   // Micro tags, checkboxes, small icon buttons
	RadiusSM    float32 = 6   // Buttons (SM/MD), menu items, hotkey caps, tooltips
	RadiusMD    float32 = 8   // Inputs, selects, list rows, inner double-shell cards, popovers
	RadiusSheet float32 = 11  // Herdr floating workspace sheet
	RadiusLG    float32 = 12  // Modals, outer double-shell settings groups, segmented tracks
	RadiusXL    float32 = 16  // Elevated chat composer card, standalone settings sheet
	RadiusPill  float32 = 999 // Status dots, pill tags, switch tracks
)

// Modular typography scale (fixed DIPs, ratio ~1.15 for dense desktop workbench).
const (
	FontXS   float32 = 11 // Section kickers, hotkeys, badges, compact meta
	FontSM   float32 = 12 // Secondary labels, descriptions, compact buttons, file tree
	FontBase float32 = 13 // Primary UI body, sidebar items, settings rows, tabs
	FontMD   float32 = 14 // Inputs, chat prose, modal body, group headings
	FontLG   float32 = 16 // Modal titles, page titles, welcome card title
	FontXL   float32 = 19 // Settings window heading
)

// Font weights (strictly 3 semantic weights; avoids arbitrary 550/650 drift).
const (
	WeightRegular  int = 400
	WeightMedium   int = 500
	WeightSemibold int = 600
)

// Standardized component & chrome heights.
const (
	ControlXS float32 = 24 // Compact chip / small button / small icon action
	ControlSM float32 = 28 // Toolbar icon button / stepper cell
	ControlMD float32 = 30 // Standard button / sidebar row / menu item
	ControlLG float32 = 36 // Prominent form input / large CTA

	HeaderH  float32 = ControlSM + 2*Space1 // Shared header with one space above and below its controls
	TabH     float32 = ControlSM            // Match the Files, Changes, and Search buttons
	ToolbarH float32 = 34                   // Unified pane & inspector sub-header (Files, Git, Diff, Editor, Chat, Find)
	FooterH  float32 = 36                   // Left sidebar status footer
)

// 4-point spatial rhythm scale.
const (
	Space1 float32 = 4
	Space2 float32 = 8
	Space3 float32 = 12
	Space4 float32 = 16
	Space5 float32 = 20
	Space6 float32 = 24
	Space7 float32 = 32
)
