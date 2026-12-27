// RecRe: records mouse and keyboard input and replays it.
package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

type application struct {
	hwnd     uintptr
	dpi      int
	mode     Mode
	macro    Macro
	rec      []Event
	recStart time.Time
	settings Settings
	keys     Keys

	capturing      HitID
	hover, pressed HitID
	notice         string
	loop           int
	typing         bool          // the speed box is open
	input          string        // what has been typed into it
	wheel          int           // scroll not yet turned into a step
	stop           chan struct{} // closed to end playback
	closing        bool
	modal          bool // a system dialog is open

	memDC, bitmap, oldBitmap uintptr
	back                     canvas
	fonts                    map[[2]int]uintptr
}

var app application

func init() {
	runtime.LockOSThread() // the window and the hooks live on one thread
}

func settingsPath(folder string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "settings.json"
	}
	return filepath.Join(dir, folder, "settings.json")
}

// loadSettings carries over the settings saved under the earlier name.
func loadSettings() Settings {
	path := settingsPath("RecRe")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		path = settingsPath("MacroRepeater")
	}
	return LoadSettings(path)
}

func fatal(text string) {
	pMessageBox.Call(0, uintptr(unsafe.Pointer(utf16(text))),
		uintptr(unsafe.Pointer(utf16("RecRe"))), 0x10)
	os.Exit(1)
}

func main() {
	app.settings = loadSettings()
	app.keys.Record, app.keys.Play = app.settings.Record, app.settings.Play
	app.fonts = map[[2]int]uintptr{}
	pCoInitializeEx.Call(0, 2 /* apartment threaded, for the file dialogs */)

	inst, _, _ := pGetModuleHandle.Call(0)
	arrow, _, _ := pLoadCursor.Call(0, 32512)
	loadIcon := func(size int32) uintptr {
		h, _, _ := pLoadImage.Call(inst, 1, 1 /* IMAGE_ICON */, uintptr(size), uintptr(size), 0)
		return h
	}
	big, small := loadIcon(metric(11)), loadIcon(metric(49))

	class := utf16("RecReWindow")
	wc := wndClassEx{
		wndProc:   syscall.NewCallback(wndProc),
		instance:  inst,
		cursor:    arrow,
		icon:      big,
		iconSm:    small,
		className: class,
	}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, _ := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		fatal("Could not register the window class.")
	}

	app.hwnd, _, _ = pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(utf16("RecRe"))), windowStyle,
		cwUseDefault, cwUseDefault, uiW, uiH, 0, 0, inst, 0)
	if app.hwnd == 0 {
		fatal("Could not create the window.")
	}
	pSendMessage.Call(app.hwnd, wmSetIcon, 1, big)
	pSendMessage.Call(app.hwnd, wmSetIcon, 0, small)

	darkTitleBar()
	dpi, _, _ := pGetDpiForWindow.Call(app.hwnd)
	app.setDPI(int(dpi))

	if err := installHooks(); err != nil {
		fatal(err.Error())
	}
	pShowWindow.Call(app.hwnd, 1)

	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func darkTitleBar() {
	if pDwmSetWindowAttribute.Find() != nil {
		return
	}
	set := func(attr uintptr, value int32) uintptr {
		r, _, _ := pDwmSetWindowAttribute.Call(app.hwnd, attr, uintptr(unsafe.Pointer(&value)), 4)
		return r
	}
	if set(20, 1) != 0 { // DWMWA_USE_IMMERSIVE_DARK_MODE
		set(19, 1) // older Windows 10 builds
	}
	// Windows 11: match the title bar to the window (colour is 0x00BBGGRR).
	set(35, int32(cBack&0xFF<<16|cBack&0xFF00|cBack>>16))
}

// setDPI resizes the window for the monitor's scaling.
func (a *application) setDPI(dpi int) {
	if dpi <= 0 {
		dpi = 96
	}
	a.dpi = dpi
	for k, f := range a.fonts {
		pDeleteObject.Call(f)
		delete(a.fonts, k)
	}
	r := rect{0, 0, int32(uiW * dpi / 96), int32(uiH * dpi / 96)}
	pAdjustWindowRectDpi.Call(uintptr(unsafe.Pointer(&r)), windowStyle, 0, 0, uintptr(dpi))
	pSetWindowPos.Call(a.hwnd, 0, 0, 0, uintptr(r.right-r.left), uintptr(r.bottom-r.top),
		0x0002|0x0004|0x0010) // no move, no z-order change, no activate
	a.redraw()
}

func (a *application) redraw() {
	pInvalidateRect.Call(a.hwnd, 0, 0)
}

// ------------------------------------------------------------------- actions

// record stores one event while recording. It runs inside a hook.
func (a *application) record(e Event) {
	if e.Kind == Move {
		if n := len(a.rec); n > 0 && a.rec[n-1].Kind == Move && a.rec[n-1].X == e.X && a.rec[n-1].Y == e.Y {
			return
		}
	}
	e.T = time.Since(a.recStart).Microseconds()
	a.rec = append(a.rec, e)
}

func (a *application) toggleRecord() {
	switch a.mode {
	case Idle:
		a.cancelCapture()
		a.rec, a.recStart, a.notice = nil, time.Now(), ""
		a.mode = Recording
		pTimeBeginPeriod.Call(1)
		pSetTimer.Call(a.hwnd, 1, 200, 0)
	case Recording:
		duration := time.Since(a.recStart).Microseconds()
		a.mode = Idle
		pKillTimer.Call(a.hwnd, 1)
		pTimeEndPeriod.Call(1)
		if events := Sanitize(a.rec, duration); len(events) > 0 {
			a.macro = Macro{Duration: duration, Events: events}
		} else {
			a.notice = "Nothing was recorded"
		}
		a.rec = nil
	}
	a.redraw()
}

func (a *application) togglePlay() {
	switch {
	case a.mode == Playing:
		a.stopPlayback()
	case a.mode == Idle && len(a.macro.Events) == 0:
		a.notice = "Nothing to play yet. Record or open a macro first."
	case a.mode == Idle:
		a.cancelCapture()
		a.mode, a.loop, a.notice = Playing, 1, ""
		pTimeBeginPeriod.Call(1)
		stop := make(chan struct{})
		a.stop = stop
		m, s, hwnd := a.macro, a.settings, a.hwnd
		go func() {
			waitForModifiers(stop)
			Play(m, s.Repeat, s.Speed, stop, inject, func(n int) {
				postMessage(hwnd, wmAppLoop, uintptr(n), 0)
			})
			postMessage(hwnd, wmAppDone, 0, 0)
		}()
	}
	a.redraw()
}

// stopPlayback asks the player to finish; wmAppDone arrives when it has.
func (a *application) stopPlayback() {
	if a.stop != nil {
		close(a.stop)
		a.stop = nil
	}
}

func (a *application) cancelCapture() {
	a.capturing, a.keys.Capturing = hNone, false
}

func (a *application) startTyping() {
	a.cancelCapture()
	a.typing, a.keys.Typing, a.input, a.notice = true, true, "", ""
}

// endTyping closes the speed box, keeping the typed number if apply is true.
func (a *application) endTyping(apply bool) {
	if !a.typing {
		return
	}
	a.typing, a.keys.Typing = false, false
	if v, ok, limited := ParseSpeed(a.input); apply && ok {
		a.settings.Speed = v
		if limited {
			a.notice = "Speed is limited to " + formatSpeed(minSpeed) + "× – " + formatSpeed(maxSpeed) + "×"
		}
		a.saveSettings()
	}
	a.redraw()
}

// scroll fine-tunes the speed when the wheel turns over the speed box.
func (a *application) scroll(wParam, lParam uintptr) {
	p := point{int32(int16(lParam)), int32(int16(lParam >> 16))} // screen position
	pScreenToClient.Call(a.hwnd, uintptr(unsafe.Pointer(&p)))
	x, y := int(p.x)*96/a.dpi, int(p.y)*96/a.dpi
	if layout(a.view()).at(x, y) != hSpeedValue {
		a.wheel = 0
		return
	}
	a.endTyping(true)
	a.wheel += int(int16(wParam >> 16)) // touchpads send less than a notch (120)
	if steps := a.wheel / 120; steps != 0 {
		a.wheel %= 120
		a.settings.Speed, a.notice = NudgeSpeed(a.settings.Speed, steps), ""
		a.saveSettings()
		a.redraw()
	}
}

func (a *application) saveSettings() {
	if err := SaveSettings(settingsPath("RecRe"), a.settings); err != nil {
		a.notice = "Could not save your settings"
	}
}

func (a *application) assignHotkey(hk Hotkey) {
	switch {
	case a.capturing == hBindRecord && hk != a.settings.Play:
		a.settings.Record = hk
	case a.capturing == hBindPlay && hk != a.settings.Record:
		a.settings.Play = hk
	case a.capturing != hNone:
		a.notice = hk.String() + " is already used by the other action"
	}
	a.capturing = hNone
	a.keys.Record, a.keys.Play = a.settings.Record, a.settings.Play
	a.saveSettings()
}

func (a *application) activate(id HitID) {
	if id != hBindRecord && id != hBindPlay {
		a.cancelCapture()
	}
	if id != hSpeedValue {
		a.endTyping(true) // a number just typed applies to this click
	}
	switch id {
	case hSpeedValue:
		if a.typing {
			a.endTyping(true)
		} else {
			a.startTyping()
		}
	case hRecord:
		a.toggleRecord()
	case hPlay:
		a.togglePlay()
	case hRepeatDown, hRepeatUp, hSpeedDown, hSpeedUp:
		dir := 1
		if id == hRepeatDown || id == hSpeedDown {
			dir = -1
		}
		if id == hRepeatDown || id == hRepeatUp {
			a.settings.Repeat = StepRepeat(a.settings.Repeat, dir)
		} else {
			a.settings.Speed = StepSpeed(a.settings.Speed, dir)
		}
		a.saveSettings()
	case hBindRecord, hBindPlay:
		if a.capturing == id {
			a.cancelCapture()
		} else {
			a.capturing, a.keys.Capturing, a.notice = id, true, ""
		}
	case hOpen:
		a.open()
	case hSave:
		a.save()
	case hClear:
		a.macro, a.notice = Macro{}, ""
	}
	a.redraw()
}

// -------------------------------------------------------------------- files

func (a *application) fileDialog(save bool) (string, bool) {
	var buf [1024]uint16
	// The filter is a list of NUL-terminated strings ending with an extra NUL.
	var filter []uint16
	for _, s := range []string{"RecRe macros (*.mrec)", "*.mrec", "All files", "*.*"} {
		u, _ := syscall.UTF16FromString(s)
		filter = append(filter, u...)
	}
	filter = append(filter, 0)
	ofn := openFileName{
		owner:   a.hwnd,
		filter:  &filter[0],
		file:    &buf[0],
		maxFile: uint32(len(buf)),
		defExt:  utf16("mrec"),
		// explorer style, keep working folder, hide "read only"
		flags: 0x00080000 | 0x8 | 0x4,
	}
	ofn.structSize = uint32(unsafe.Sizeof(ofn))
	proc := pGetOpenFileName
	if save {
		proc = pGetSaveFileName
		ofn.flags |= 0x2 | 0x800 // confirm overwrite, folder must exist
	} else {
		ofn.flags |= 0x1000 // file must exist
	}
	a.modal = true
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&ofn)))
	a.modal = false
	return syscall.UTF16ToString(buf[:]), r != 0
}

func (a *application) save() {
	path, ok := a.fileDialog(true)
	if !ok {
		return
	}
	b, err := EncodeMacro(a.macro)
	if err == nil {
		err = os.WriteFile(path, b, 0o644)
	}
	a.notice = "Saved " + filepath.Base(path)
	if err != nil {
		a.notice = "Could not save that file"
	}
}

func (a *application) open() {
	path, ok := a.fileDialog(false)
	if !ok {
		return
	}
	b, err := os.ReadFile(path)
	var m Macro
	if err == nil {
		m, err = DecodeMacro(b)
	}
	if err != nil {
		a.notice = "Could not open that file: it is not a valid macro"
		return
	}
	a.macro, a.notice = m, "Opened "+filepath.Base(path)
}

// ------------------------------------------------------------------ painting

func (a *application) view() View {
	v := View{
		Mode: a.mode, Settings: a.settings, Loop: a.loop, Capturing: a.capturing,
		Notice: a.notice, Typing: a.typing, Input: a.input, Hover: a.hover, Pressed: a.pressed,
		Count: len(a.macro.Events), Duration: a.macro.Duration,
	}
	if a.mode == Recording {
		v.Count, v.Duration = len(a.rec), time.Since(a.recStart).Microseconds()
	}
	return v
}

// buffer makes sure the off-screen bitmap matches the window size.
func (a *application) buffer(w, h int) bool {
	if a.memDC != 0 && a.back.w == w && a.back.h == h {
		return true
	}
	if a.memDC == 0 {
		a.memDC, _, _ = pCreateCompatibleDC.Call(0)
	}
	bi := bitmapInfo{width: int32(w), height: int32(-h), planes: 1, bits: 32}
	bi.size = 40
	var bits unsafe.Pointer
	bmp, _, _ := pCreateDIBSection.Call(a.memDC, uintptr(unsafe.Pointer(&bi)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return false
	}
	old, _, _ := pSelectObject.Call(a.memDC, bmp)
	if a.bitmap == 0 {
		a.oldBitmap = old
	} else {
		pDeleteObject.Call(a.bitmap)
	}
	a.bitmap = bmp
	a.back = canvas{pix: unsafe.Slice((*uint32)(bits), w*h), w: w, h: h}
	return true
}

func (a *application) font(size int, bold bool) uintptr {
	weight := 400
	if bold {
		weight = 600
	}
	key := [2]int{size, weight}
	if f := a.fonts[key]; f != 0 {
		return f
	}
	f, _, _ := pCreateFont.Call(uintptr(-(size * a.dpi / 96)), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1 /* default charset */, 0, 0, 5 /* ClearType */, 0,
		uintptr(unsafe.Pointer(utf16("Segoe UI"))))
	a.fonts[key] = f
	return f
}

func (a *application) paint() {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))

	var rc rect
	pGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := int(rc.right), int(rc.bottom)
	if w <= 0 || h <= 0 || !a.buffer(w, h) {
		return
	}

	s := layout(a.view())
	scale := float64(a.dpi) / 96
	pGdiFlush.Call()
	a.back.draw(s, scale)

	pSetBkMode.Call(a.memDC, 1 /* transparent */)
	px := func(v int) int32 { return int32(v * a.dpi / 96) }
	for _, l := range s.labels {
		old, _, _ := pSelectObject.Call(a.memDC, a.font(l.size, l.bold))
		c := l.color
		pSetTextColor.Call(a.memDC, uintptr(c&0xFF<<16|c&0xFF00|c>>16))
		r := rect{px(l.x), px(l.y), px(l.x + l.w), px(l.y + l.h)}
		// single line, vertically centred, no "&" shortcuts, "…" if too long
		flags := uintptr(0x20 | 0x4 | 0x800 | 0x8000)
		switch l.align {
		case alignCenter:
			flags |= 0x1
		case alignRight:
			flags |= 0x2
		}
		text, _ := syscall.UTF16FromString(l.s)
		pDrawText.Call(a.memDC, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1),
			uintptr(unsafe.Pointer(&r)), flags)
		pSelectObject.Call(a.memDC, old)
	}
	pBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), a.memDC, 0, 0, 0x00CC0020 /* SRCCOPY */)
}

func (a *application) cleanup() {
	removeHooks()
	for _, f := range a.fonts {
		pDeleteObject.Call(f)
	}
	if a.memDC != 0 {
		pSelectObject.Call(a.memDC, a.oldBitmap)
		pDeleteObject.Call(a.bitmap)
		pDeleteDC.Call(a.memDC)
	}
}

// ------------------------------------------------------------ window messages

// hitAt returns the control under a mouse message position.
func (a *application) hitAt(lParam uintptr) HitID {
	x, y := int(int16(lParam)), int(int16(lParam>>16))
	return layout(a.view()).at(x*96/a.dpi, y*96/a.dpi)
}

// replayed reports whether the current mouse message came from our own playback.
func replayed() bool {
	r, _, _ := pGetMessageExtraInfo.Call()
	return r == ownInput
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := &app
	switch message {
	case wmPaint:
		a.paint()
		return 0
	case wmEraseBkgnd:
		return 1
	case wmMouseMove:
		if h := a.hitAt(lParam); h != a.hover {
			a.hover = h
			a.redraw()
		}
		t := trackMouseEvent{flags: 2 /* TME_LEAVE */, hwnd: hwnd}
		t.size = uint32(unsafe.Sizeof(t))
		pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
		return 0
	case wmMouseLeave:
		a.hover = hNone
		a.redraw()
		return 0
	case wmSetCursor:
		if lParam&0xFFFF == 1 /* client area */ && a.hover != hNone {
			hand, _, _ := pLoadCursor.Call(0, 32649)
			pSetCursor.Call(hand)
			return 1
		}
	case wmLButtonDown:
		if !replayed() {
			a.pressed = a.hitAt(lParam)
			a.hover = a.pressed
			pSetCapture.Call(hwnd)
			a.redraw()
		}
		return 0
	case wmLButtonUp:
		if !replayed() {
			id, was := a.hitAt(lParam), a.pressed
			a.pressed = hNone
			pReleaseCapture.Call()
			if id != hNone && id == was {
				a.activate(id)
			} else {
				if id == hNone {
					a.endTyping(true)
				}
				a.redraw()
			}
		}
		return 0
	case wmCaptureChange:
		if a.pressed != hNone {
			a.pressed = hNone
			a.redraw()
		}
		return 0
	case wmActivate:
		if wParam&0xFFFF == 0 { // window lost focus
			a.endTyping(true)
			if a.capturing != hNone {
				a.cancelCapture()
				a.redraw()
			}
		}
	case wmChar:
		if a.typing {
			switch r := rune(wParam); r {
			case 13: // Enter
				a.endTyping(true)
			case 27: // Esc
				a.endTyping(false)
			default:
				a.input = TypeSpeed(a.input, r)
			}
			a.redraw()
		}
		return 0
	case wmMouseWheel:
		if a.mode == Idle && !replayed() {
			a.scroll(wParam, lParam)
		}
		return 0
	case wmTimer:
		a.redraw()
		return 0
	case wmAppAction:
		a.endTyping(true)
		switch Action(wParam) {
		case ToggleRecord:
			a.toggleRecord()
		case TogglePlay:
			a.togglePlay()
		case Captured:
			a.assignHotkey(Hotkey{VK: uint16(lParam), Mods: uint8(lParam >> 16)})
		case CaptureCancelled:
			a.capturing = hNone
		}
		a.redraw()
		return 0
	case wmAppLoop:
		a.loop = int(wParam)
		a.redraw()
		return 0
	case wmAppDone:
		a.notice = "Playback finished"
		if a.stop == nil {
			a.notice = "Playback stopped"
		}
		a.stopPlayback()
		a.mode = Idle
		pTimeEndPeriod.Call(1)
		if a.closing {
			pDestroyWindow.Call(hwnd)
		}
		a.redraw()
		return 0
	case wmDpiChanged:
		var suggested rect
		pMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
		a.setDPI(int(wParam >> 16 & 0xFFFF))
		pSetWindowPos.Call(hwnd, 0, uintptr(suggested.left), uintptr(suggested.top), 0, 0,
			0x0001|0x0004|0x0010) // no resize, no z-order change, no activate
		return 0
	case wmClose:
		a.endTyping(true)
		if a.mode == Playing { // let the player release its keys first
			a.closing = true
			a.stopPlayback()
			return 0
		}
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		a.cleanup()
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}
