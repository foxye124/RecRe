// Capturing input with low-level hooks and replaying it with SendInput.
package main

import (
	"errors"
	"syscall"
	"time"
	"unsafe"
)

// ownInput tags the input this program generates, so that playback can never
// trigger a hotkey or be recorded again.
const ownInput uintptr = 0x4D524550

var (
	keyHookHandle, mouseHookHandle uintptr

	keyCallback   = syscall.NewCallback(keyboardProc)
	mouseCallback = syscall.NewCallback(mouseProc)
)

func installHooks() error {
	inst, _, _ := pGetModuleHandle.Call(0)
	keyHookHandle, _, _ = pSetWindowsHookEx.Call(whKeyboardLL, keyCallback, inst, 0)
	mouseHookHandle, _, _ = pSetWindowsHookEx.Call(whMouseLL, mouseCallback, inst, 0)
	if keyHookHandle == 0 || mouseHookHandle == 0 {
		return errors.New("Windows refused to install the keyboard and mouse hooks")
	}
	return nil
}

func removeHooks() {
	pUnhookWindowsHookEx.Call(keyHookHandle)
	pUnhookWindowsHookEx.Call(mouseHookHandle)
}

func keyboardProc(code int32, wParam uintptr, k *kbdHook) uintptr {
	if code == 0 && k.extra != ownInput && !app.modal {
		down := wParam == wmKeyDown || wParam == wmSysKeyDown
		vk := uint16(k.vk)
		app.keys.DropStale(physicallyDown)
		act, chosen, swallow := app.keys.Feed(vk, down)
		if act == TogglePlay && app.mode == Playing {
			// Stop at once: very fast playback can delay queued messages.
			app.stopPlayback()
		} else if act != NoAction {
			// Act later: a hook has to return quickly.
			postMessage(app.hwnd, wmAppAction, uintptr(act), uintptr(chosen.VK)|uintptr(chosen.Mods)<<16)
		}
		if swallow {
			return 1
		}
		if app.mode == Recording {
			e := Event{Kind: KeyUp, VK: vk, Scan: uint16(k.scan), Ext: k.flags&llkhfExtended != 0}
			if down {
				e.Kind = KeyDown
			}
			if vk != vkPacket {
				e.Scan &= 0xFF // AltGr reports a flag in the high byte
			}
			app.record(e)
		}
	}
	r, _, _ := pCallNextHookEx.Call(0, uintptr(code), wParam, uintptr(unsafe.Pointer(k)))
	return r
}

func mouseProc(code int32, wParam uintptr, m *mouseHook) uintptr {
	if code == 0 && m.extra != ownInput && app.mode == Recording {
		e := Event{X: m.pt.x, Y: m.pt.y}
		high := uint16(m.mouseData >> 16)
		switch wParam {
		case wmMouseMove:
			e.Kind = Move
		case wmLButtonDown:
			e.Kind, e.Btn = ButtonDown, BtnLeft
		case wmLButtonUp:
			e.Kind, e.Btn = ButtonUp, BtnLeft
		case wmRButtonDown:
			e.Kind, e.Btn = ButtonDown, BtnRight
		case wmRButtonUp:
			e.Kind, e.Btn = ButtonUp, BtnRight
		case wmMButtonDown:
			e.Kind, e.Btn = ButtonDown, BtnMiddle
		case wmMButtonUp:
			e.Kind, e.Btn = ButtonUp, BtnMiddle
		case wmXButtonDown:
			e.Kind, e.Btn = ButtonDown, BtnX1+uint8(high-1)
		case wmXButtonUp:
			e.Kind, e.Btn = ButtonUp, BtnX1+uint8(high-1)
		case wmMouseWheel:
			e.Kind, e.Delta = Wheel, int16(high)
		case wmMouseHWheel:
			e.Kind, e.Delta = HWheel, int16(high)
		}
		// Clicks on our own window (the Stop button) are not part of the macro.
		press := e.Kind == ButtonDown || e.Kind == Wheel || e.Kind == HWheel
		if e.Kind != 0 && !(press && overOwnWindow(m.pt)) {
			app.record(e)
		}
	}
	r, _, _ := pCallNextHookEx.Call(0, uintptr(code), wParam, uintptr(unsafe.Pointer(m)))
	return r
}

func overOwnWindow(p point) bool {
	h, _, _ := pWindowFromPoint.Call(uintptr(uint32(p.x)) | uintptr(uint32(p.y))<<32)
	root, _, _ := pGetAncestor.Call(h, 2 /* GA_ROOT */)
	return root == app.hwnd
}

func send(p unsafe.Pointer) {
	pSendInput.Call(1, uintptr(p), 40)
}

// inject replays one event.
func inject(e Event) {
	switch e.Kind {
	case KeyDown, KeyUp:
		in := keyInput{typ: inputKeyboard, vk: e.VK, scan: e.Scan, extra: ownInput}
		if e.VK == vkPacket {
			in.vk, in.flags = 0, keyUnicode
		} else if e.Ext {
			in.flags = keyExtended
		}
		if e.Kind == KeyUp {
			in.flags |= keyUp
		}
		send(unsafe.Pointer(&in))
		return
	}

	in := mouseInput{typ: inputMouse, extra: ownInput}
	if !e.InPlace {
		in.dx = Normalize(e.X, metric(76), metric(78)) // virtual screen x, width
		in.dy = Normalize(e.Y, metric(77), metric(79)) // virtual screen y, height
		in.flags = mouseMove | mouseAbsolute | mouseVirtualDesk
	}
	down := e.Kind == ButtonDown
	pick := func(d, u uint32) uint32 {
		if down {
			return d
		}
		return u
	}
	switch e.Kind {
	case ButtonDown, ButtonUp:
		switch e.Btn {
		case BtnLeft:
			in.flags |= pick(mouseLeftDown, mouseLeftUp)
		case BtnRight:
			in.flags |= pick(mouseRightDown, mouseRightUp)
		case BtnMiddle:
			in.flags |= pick(mouseMiddleDown, mouseMiddleUp)
		case BtnX1, BtnX2:
			in.flags |= pick(mouseXDown, mouseXUp)
			in.data = uint32(e.Btn-BtnX1) + 1
		}
	case Wheel:
		in.flags |= mouseWheel
		in.data = uint32(int32(e.Delta))
	case HWheel:
		in.flags |= mouseHWheel
		in.data = uint32(int32(e.Delta))
	}
	send(unsafe.Pointer(&in))
}

// waitForModifiers gives the user time to let go of Ctrl, Shift or Alt after a
// combined hotkey, so they do not mix with the replayed keys.
func waitForModifiers(stop <-chan struct{}) {
	for i := 0; i < 200; i++ {
		if !physicallyDown(vkControl) && !physicallyDown(vkShift) && !physicallyDown(vkMenu) {
			return
		}
		select {
		case <-stop:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}
