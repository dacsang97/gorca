package icons

// Glyphs of the chat pane: tool categories, plan marks and composer options.
var (
	ChatReply    = lucideSVG(`<path d="m9 17-5-5 5-5"/><path d="M4 12h9a7 7 0 0 1 7 7v1"/>`)
	GitFork      = lucideSVG(`<circle cx="12" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><circle cx="18" cy="6" r="3"/><path d="M18 9v2c0 .6-.4 1-1 1H7c-.6 0-1-.4-1-1V9"/><path d="M12 12v3"/>`)
	ChatThinking = lucideSVG(`<path d="M12 18V5"/><path d="M15 13a4.17 4.17 0 0 1 -3 -4 4.17 4.17 0 0 1 -3 4"/><path d="M17.707 6.294A3 3 0 1 0 12 5a3 3 0 1 0 -5.707 1.294"/><path d="M17.996 5.125a4 4 0 0 1 2.526 5.77"/><path d="M18 18a4 4 0 0 0 2 -7.465"/><path d="M19.967 17.482a4 4 0 1 1 -7.967 .517 4 4 0 1 1 -7.967 -.517"/><path d="M6 18a4 4 0 0 1 -2 -7.465"/><path d="M6.004 5.125a4 4 0 0 0 -2.526 5.77"/>`)
	ChatRead     = lucideSVG(`<path d="M2.062 12.348a1 1 0 0 1 0 -.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1 -19.876 0"/><circle cx="12" cy="12" r="3"/>`)
	ChatEdit     = lucideSVG(`<path d="M21.174 6.812a1 1 0 0 0 -3.986 -3.987L3.842 16.174a2 2 0 0 0 -.5 .83l-1.321 4.352a.5 .5 0 0 0 .623 .622l4.353 -1.32a2 2 0 0 0 .83 -.497z"/><path d="m15 5 4 4"/>`)
	ChatTool     = lucideSVG(`<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.106 -3.105c.32 -.322 .863 -.22 .983 .218a6 6 0 0 1 -8.259 7.057l-7.91 7.91a1 1 0 0 1 -2.999 -3l7.91 -7.91a6 6 0 0 1 7.057 -8.259c.438 .12 .54 .662 .219 .984z"/>`)
	ChatPlug     = lucideSVG(`<path d="M12 22v-5"/><path d="M15 8V2"/><path d="M17 8a1 1 0 0 1 1 1v4a4 4 0 0 1 -4 4h-4a4 4 0 0 1 -4 -4V9a1 1 0 0 1 1 -1z"/><path d="M9 8V2"/>`)
	ChatPlan     = lucideSVG(`<path d="M13 5h8"/><path d="M13 12h8"/><path d="M13 19h8"/><path d="m3 17 2 2 4 -4"/><path d="m3 7 2 2 4 -4"/>`)
	ChatTaskOpen = lucideSVG(`<circle cx="12" cy="12" r="10"/>`)
	ChatTaskNow  = lucideSVG(`<circle cx="12" cy="12" r="1"/><circle cx="12" cy="12" r="10"/>`)
	ChatStop     = lucideSVG(`<rect width="14" height="14" x="5" y="5" rx="2" fill="currentColor"/>`)
	ChatFast     = lucideSVG(`<path d="M15.914 4a1.5 1.5 0 0 0 -2.474 -1.561l-9 9A1.5 1.5 0 0 0 5.5 14h4.002a.5 .5 0 0 1 .471 .666L8.086 20a1.5 1.5 0 0 0 2.475 1.56l9 -9A1.5 1.5 0 0 0 18.5 10h-3.997a.5 .5 0 0 1 -.472 -.667z"/>`)
	ChatPicture  = lucideSVG(`<rect width="18" height="18" x="3" y="3" rx="2" ry="2"/><circle cx="9" cy="9" r="2"/><path d="m21 15 -3.086 -3.086a2 2 0 0 0 -2.828 0L6 21"/>`)
	ChatEffort   = lucideSVG(`<path d="m12 14 4 -4"/><path d="M3.34 19a10 10 0 1 1 17.32 0"/>`)
	ChatQuestion = lucideSVG(`<path d="M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413 -.998a2 2 0 0 1 1.099 .092 10 10 0 1 0 -4.777 -4.719"/><path d="M9 9.5a3 2.5 0 0 1 6 0c0 2 -2 2 -3 3.5"/><path d="M12 17h.01"/>`)
	ChatApproval = lucideSVG(`<path d="M20 13c0 5 -3.5 7.5 -7.66 8.95a1 1 0 0 1 -.67 -.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1 -1c2 0 4.5 -1.2 6.24 -2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="M9 9.5a3 2.5 0 0 1 6 0c0 2 -2 2 -3 3.5"/><path d="M12 17h.01"/>`)
	ChatQueued   = lucideSVG(`<path d="M16 5H3"/><path d="M16 12H3"/><path d="M9 19H3"/><path d="m16 16 -3 3 3 3"/><path d="M21 5v12a2 2 0 0 1 -2 2h-6"/>`)
)
