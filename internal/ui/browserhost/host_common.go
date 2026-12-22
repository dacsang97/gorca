package browserhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

// backgroundPage is a page kept laid out at its capture size out of sight.
type backgroundPage struct {
	id            string
	view          ui.NativeWebView
	width, height float32
}

// renderBackgroundPages mounts the pages for as long as they are listed.
func renderBackgroundPages(pages func() []backgroundPage) {
	list := ui.NewMemoFunc(pages, slices.Equal)
	// A row made of the page alone outlives a change of the capture size.
	type mounted struct {
		id   string
		view ui.NativeWebView
	}
	mounts := ui.NewMemoFunc(func() []mounted {
		pages := list.Get()
		out := make([]mounted, len(pages))
		for i, page := range pages {
			out[i] = mounted{page.id, page.view}
		}
		return out
	}, slices.Equal)
	ui.For(mounts, func(m mounted) mounted { return m }, func(m mounted) {
		var width, height float32 // Kept by a page on its way out.
		size := func() (float32, float32) {
			for _, page := range list.Get() {
				if page.id == m.id {
					width, height = page.width, page.height
				}
			}
			return width, height
		}
		renderBackgroundWebView(m.id, m.view,
			func() float32 { w, _ := size(); return w },
			func() float32 { _, h := size(); return h })
	})
}

func renderBackgroundWebView(pageID string, wv ui.NativeWebView, width, height func() float32) {
	// Keep the native view laid out at the capture size. MyGo unmounts fully
	// clipped views, so park it in a nonempty, transparent clip behind the chrome.
	ui.Box().
		Key("gorca-bg-wv-"+pageID).
		Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(1), s.Height(1), s.ZIndex(-1), s.Opacity(0), s.Overflow(s.Clip)).
		IgnoreInput(true).
		AccessHidden(true).
		Children(func() {
			ui.WebView(wv).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(width), s.Height(height))
		})
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// TranscodeCapturedPNG decodes a raw PNG screenshot from `mygo.WebView.CapturePage()`,
// downscales it proportionally when exceeding `(maxWidth, maxHeight)`, and encodes JPEG or PNG.
func TranscodeCapturedPNG(pngBytes []byte, format string, quality, maxWidth, maxHeight int) ([]byte, int, int, error) {
	if len(pngBytes) == 0 {
		return nil, 0, 0, errors.New("browserhost: empty PNG capture")
	}
	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("browserhost: decode captured PNG: %w", err)
	}
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, errors.New("browserhost: zero-dimension PNG capture")
	}

	dstW, dstH := srcW, srcH
	if maxWidth > 0 && maxHeight > 0 && (srcW > maxWidth || srcH > maxHeight) {
		scale := math.Min(float64(maxWidth)/float64(srcW), float64(maxHeight)/float64(srcH))
		dstW = max(1, int(math.Round(float64(srcW)*scale)))
		dstH = max(1, int(math.Round(float64(srcH)*scale)))
	}

	target := src
	if dstW != srcW || dstH != srcH {
		scaled := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), src, b, draw.Over, nil)
		target = scaled
	}

	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	if fmtNorm == "png" {
		if dstW == srcW && dstH == srcH {
			cp := append([]byte(nil), pngBytes...)
			return cp, dstW, dstH, nil
		}
		var out bytes.Buffer
		if err := png.Encode(&out, target); err != nil {
			return nil, 0, 0, err
		}
		return out.Bytes(), dstW, dstH, nil
	}

	q := quality
	if q <= 0 {
		q = 72
	}
	q = clampInt(q, 30, 95)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, target, &jpeg.Options{Quality: q}); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), dstW, dstH, nil
}

type domViewportMetrics struct {
	ScrollX     float64 `json:"scrollX"`
	ScrollY     float64 `json:"scrollY"`
	InnerWidth  int     `json:"innerWidth"`
	InnerHeight int     `json:"innerHeight"`
	DPR         float64 `json:"dpr"`
	Title       string  `json:"title"`
	Href        string  `json:"href"`
}

func parseDOMViewportMetrics(val any) domViewportMetrics {
	var out domViewportMetrics
	switch v := val.(type) {
	case string:
		_ = json.Unmarshal([]byte(v), &out)
	case map[string]any:
		raw, _ := json.Marshal(v)
		_ = json.Unmarshal(raw, &out)
	}
	if out.DPR <= 0 {
		out.DPR = 1
	}
	return out
}

func buildViewportMetricsJS() string {
	return `(() => JSON.stringify({
  scrollX: Number(window.scrollX || window.pageXOffset || 0),
  scrollY: Number(window.scrollY || window.pageYOffset || 0),
  innerWidth: Math.round(Number(window.innerWidth || document.documentElement.clientWidth || 0)),
  innerHeight: Math.round(Number(window.innerHeight || document.documentElement.clientHeight || 0)),
  dpr: Number(window.devicePixelRatio || 1),
  title: String(document.title || ''),
  href: String(location.href || '')
}))()`
}

func buildClickJS(x, y, radius float64, button string) string {
	args, _ := json.Marshal(struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Radius float64 `json:"radius"`
		Button string  `json:"button"`
	}{X: x, Y: y, Radius: radius, Button: button})
	return fmt.Sprintf(`((cfg) => {
  const interactiveSel = 'a,button,input,textarea,select,summary,label,[role="button"],[role="link"],[role="tab"],[role="menuitem"],[role="checkbox"],[role="switch"],[tabindex],[onclick],[contenteditable="true"]';
  const isInteractive = (el) => !!(el && el.closest && el.closest(interactiveSel));
  let cx = cfg.x, cy = cfg.y;
  let el = document.elementFromPoint(cx, cy);
  if (cfg.button !== 'right' && cfg.radius > 0 && !isInteractive(el)) {
    const r = Math.min(cfg.radius, 36);
    const steps = [
      [0, -0.5], [0.5, 0], [0, 0.5], [-0.5, 0],
      [0, -1], [0.7, -0.7], [1, 0], [0.7, 0.7], [0, 1], [-0.7, 0.7], [-1, 0], [-0.7, -0.7]
    ];
    for (const [dx, dy] of steps) {
      const tx = cfg.x + dx * r, ty = cfg.y + dy * r;
      const cand = document.elementFromPoint(tx, ty);
      if (isInteractive(cand)) {
        el = cand.closest(interactiveSel) || cand;
        cx = tx; cy = ty;
        break;
      }
    }
  }
  if (!el) el = document.body || document.documentElement;
  if (!el) return false;
  const btn = cfg.button === 'right' ? 2 : 0;
  const btns = cfg.button === 'right' ? 2 : 1;
  const evInit = { bubbles: true, cancelable: true, composed: true, view: window, clientX: cx, clientY: cy, button: btn, buttons: btns };
  el.dispatchEvent(new PointerEvent('pointermove', { ...evInit, pointerId: 1, pointerType: 'touch' }));
  el.dispatchEvent(new MouseEvent('mousemove', evInit));
  el.dispatchEvent(new PointerEvent('pointerdown', { ...evInit, pointerId: 1, pointerType: 'touch', isPrimary: true }));
  const downOk = el.dispatchEvent(new MouseEvent('mousedown', evInit));
  const focusTarget = (el.closest && el.closest('input,textarea,select,button,a,[tabindex],[contenteditable="true"]')) || el;
  if (downOk && focusTarget && typeof focusTarget.focus === 'function') {
    try { focusTarget.focus({ preventScroll: true }); } catch (_) { try { focusTarget.focus(); } catch (_) {} }
  }
  el.dispatchEvent(new PointerEvent('pointerup', { ...evInit, buttons: 0, pointerId: 1, pointerType: 'touch', isPrimary: true }));
  el.dispatchEvent(new MouseEvent('mouseup', { ...evInit, buttons: 0 }));
  if (cfg.button === 'right') {
    el.dispatchEvent(new MouseEvent('contextmenu', evInit));
  } else if (typeof el.click === 'function' && (el.tagName === 'INPUT' || el.tagName === 'LABEL' || el.tagName === 'SUMMARY')) {
    el.click();
  } else {
    el.dispatchEvent(new MouseEvent('click', { ...evInit, buttons: 0, detail: 1 }));
    const anchor = el.closest && el.closest('a[href]');
    if (anchor && anchor.href && (!anchor.target || anchor.target === '_self')) {
      const h = anchor.getAttribute('href') || '';
      if (h && !h.startsWith('#') && !h.toLowerCase().startsWith('javascript:')) {
        location.assign(anchor.href);
      }
    }
  }
  return true;
})(%s)`, string(args))
}

func buildPointerEventJS(kind string, x, y float64, button string) string {
	args, _ := json.Marshal(struct {
		Kind   string  `json:"kind"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Button string  `json:"button"`
	}{Kind: kind, X: x, Y: y, Button: button})
	return fmt.Sprintf(`((cfg) => {
  window.__gorcaPtr = window.__gorcaPtr || { x: 0, y: 0 };
  if (cfg.kind === 'move') { window.__gorcaPtr.x = cfg.x; window.__gorcaPtr.y = cfg.y; }
  const cx = cfg.kind === 'move' ? cfg.x : window.__gorcaPtr.x;
  const cy = cfg.kind === 'move' ? cfg.y : window.__gorcaPtr.y;
  const el = document.elementFromPoint(cx, cy) || document.body || document.documentElement;
  if (!el) return false;
  const btn = cfg.button === 'right' ? 2 : 0;
  const btns = cfg.kind === 'up' ? 0 : (cfg.button === 'right' ? 2 : 1);
  const init = { bubbles: true, cancelable: true, composed: true, view: window, clientX: cx, clientY: cy, button: btn, buttons: btns };
  if (cfg.kind === 'move') {
    el.dispatchEvent(new PointerEvent('pointermove', { ...init, pointerId: 1 }));
    el.dispatchEvent(new MouseEvent('mousemove', init));
  } else if (cfg.kind === 'down') {
    el.dispatchEvent(new PointerEvent('pointerdown', { ...init, pointerId: 1, isPrimary: true }));
    el.dispatchEvent(new MouseEvent('mousedown', init));
    if (typeof el.focus === 'function') { try { el.focus({ preventScroll: true }); } catch (_) {} }
  } else if (cfg.kind === 'up') {
    el.dispatchEvent(new PointerEvent('pointerup', { ...init, pointerId: 1, isPrimary: true }));
    el.dispatchEvent(new MouseEvent('mouseup', init));
  }
  return true;
})(%s)`, string(args))
}

func buildWheelJS(x, y, deltaX, deltaY float64) string {
	args, _ := json.Marshal(struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		DeltaX float64 `json:"deltaX"`
		DeltaY float64 `json:"deltaY"`
	}{X: x, Y: y, DeltaX: deltaX, DeltaY: deltaY})
	return fmt.Sprintf(`((cfg) => {
  const target = document.elementFromPoint(cfg.x, cfg.y) || document.scrollingElement || document.documentElement;
  let prevented = false;
  if (target) {
    const we = new WheelEvent('wheel', {
      bubbles: true, cancelable: true, composed: true, view: window,
      clientX: cfg.x, clientY: cfg.y, deltaX: cfg.deltaX, deltaY: cfg.deltaY, deltaMode: 0
    });
    prevented = !target.dispatchEvent(we);
  }
  if (!prevented) {
    let scrolled = false;
    let cur = target;
    while (cur && cur !== document.body && cur !== document.documentElement) {
      const st = window.getComputedStyle(cur);
      const canY = cfg.deltaY !== 0 && /(auto|scroll|overlay)/.test(st.overflowY) && cur.scrollHeight > cur.clientHeight;
      const canX = cfg.deltaX !== 0 && /(auto|scroll|overlay)/.test(st.overflowX) && cur.scrollWidth > cur.clientWidth;
      if (canY || canX) {
        const prevTop = cur.scrollTop, prevLeft = cur.scrollLeft;
        cur.scrollBy(cfg.deltaX, cfg.deltaY);
        if (cur.scrollTop !== prevTop || cur.scrollLeft !== prevLeft) {
          scrolled = true;
          break;
        }
      }
      cur = cur.parentElement;
    }
    if (!scrolled) {
      window.scrollBy(cfg.deltaX, cfg.deltaY);
    }
  }
  return JSON.stringify({
    scrollX: Number(window.scrollX || 0),
    scrollY: Number(window.scrollY || 0)
  });
})(%s)`, string(args))
}

func buildInsertTextJS(text string) string {
	args, _ := json.Marshal(text)
	return fmt.Sprintf(`((txt) => {
  const el = document.activeElement;
  if (!el) return false;
  if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
    const start = typeof el.selectionStart === 'number' ? el.selectionStart : (el.value || '').length;
    const end = typeof el.selectionEnd === 'number' ? el.selectionEnd : start;
    if (typeof el.setRangeText === 'function') {
      el.setRangeText(txt, start, end, 'end');
    } else {
      const v = el.value || '';
      el.value = v.slice(0, start) + txt + v.slice(end);
    }
    el.dispatchEvent(new InputEvent('input', { bubbles: true, data: txt, inputType: 'insertText' }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  }
  if (el.isContentEditable) {
    document.execCommand('insertText', false, txt);
    return true;
  }
  return false;
})(%s)`, string(args))
}

func buildKeypressJS(key string, modifiers []string) string {
	args, _ := json.Marshal(struct {
		Key       string   `json:"key"`
		Modifiers []string `json:"modifiers"`
	}{Key: key, Modifiers: modifiers})
	return fmt.Sprintf(`((cfg) => {
  const mods = new Set((cfg.modifiers || []).map((m) => String(m).toLowerCase()));
  const init = {
    key: cfg.key,
    bubbles: true,
    cancelable: true,
    composed: true,
    altKey: mods.has('alt'),
    ctrlKey: mods.has('control') || mods.has('ctrl'),
    metaKey: mods.has('meta') || mods.has('cmd') || mods.has('command'),
    shiftKey: mods.has('shift')
  };
  const el = document.activeElement || document.body || document.documentElement;
  if (!el) return false;
  const notPrevented = el.dispatchEvent(new KeyboardEvent('keydown', init));
  if (notPrevented) {
    if (cfg.key === 'Backspace' && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA')) {
      const s = typeof el.selectionStart === 'number' ? el.selectionStart : (el.value || '').length;
      const e = typeof el.selectionEnd === 'number' ? el.selectionEnd : s;
      if (s !== e) {
        el.setRangeText('', s, e, 'end');
      } else if (s > 0) {
        el.setRangeText('', s - 1, s, 'end');
      }
      el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'deleteContentBackward' }));
    } else if (cfg.key === 'Enter') {
      if (el.tagName === 'TEXTAREA' && !init.metaKey && !init.ctrlKey) {
        const s = typeof el.selectionStart === 'number' ? el.selectionStart : (el.value || '').length;
        const e = typeof el.selectionEnd === 'number' ? el.selectionEnd : s;
        el.setRangeText('\n', s, e, 'end');
        el.dispatchEvent(new InputEvent('input', { bubbles: true, data: '\n', inputType: 'insertLineBreak' }));
      } else if (el.form && typeof el.form.requestSubmit === 'function') {
        el.form.requestSubmit();
      } else if ((el.tagName === 'BUTTON' || el.tagName === 'A') && typeof el.click === 'function') {
        el.click();
      }
    }
  }
  el.dispatchEvent(new KeyboardEvent('keyup', init));
  return true;
})(%s)`, string(args))
}
