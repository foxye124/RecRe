// Platform-independent logic: the macro model, playback timing, hotkeys and
// settings. Nothing in this file talks to Windows, so it can be unit tested.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Kind is the type of a recorded input event.
type Kind uint8

const (
	Move Kind = iota + 1
	ButtonDown
	ButtonUp
	Wheel
	HWheel
	KeyDown
	KeyUp
)

// Mouse buttons.
const (
	BtnLeft uint8 = iota + 1
	BtnRight
	BtnMiddle
	BtnX1
	BtnX2
)

// Virtual-key codes used by the logic.
const (
	vkShift    = 0x10
	vkControl  = 0x11
	vkMenu     = 0x12
	vkEscape   = 0x1B
	vkLWin     = 0x5B
	vkRWin     = 0x5C
	vkF8       = 0x77
	vkF9       = 0x78
	vkLShift   = 0xA0
	vkRShift   = 0xA1
	vkLControl = 0xA2
	vkRControl = 0xA3
	vkLMenu    = 0xA4
	vkRMenu    = 0xA5
	vkPacket   = 0xE7 // Unicode character injected by another program
)

// Event is one recorded mouse or keyboard action.
type Event struct {
	T     int64  `json:"t"` // microseconds since the recording started
	Kind  Kind   `json:"k"`
	X     int32  `json:"x,omitempty"` // screen pixels
	Y     int32  `json:"y,omitempty"`
	Btn   uint8  `json:"b,omitempty"`
	Delta int16  `json:"d,omitempty"` // wheel movement
	VK    uint16 `json:"vk,omitempty"`
	Scan  uint16 `json:"sc,omitempty"`
	Ext   bool   `json:"ext,omitempty"`

	// InPlace marks a safety release: press no further, do not move the cursor.
	InPlace bool `json:"-"`
}

// Macro is a finished recording.
type Macro struct {
	Duration int64   // microseconds, including the pause before "stop"
	Events   []Event // ordered by T
}

// ---------------------------------------------------------------- held input

type holdID struct {
	key  bool
	code uint16
	ext  bool
}

func holdOf(e Event) (id holdID, down, ok bool) {
	switch e.Kind {
	case KeyDown, KeyUp:
		return holdID{true, e.VK, e.Ext}, e.Kind == KeyDown, true
	case ButtonDown, ButtonUp:
		return holdID{false, uint16(e.Btn), false}, e.Kind == ButtonDown, true
	}
	return holdID{}, false, false
}

// held tracks which keys and buttons are currently pressed.
type held struct{ list []Event }

func (h *held) index(id holdID) int {
	for i, e := range h.list {
		if other, _, _ := holdOf(e); other == id {
			return i
		}
	}
	return -1
}

// apply updates the state. It returns false for a release of something that
// was not pressed.
func (h *held) apply(e Event) bool {
	id, down, ok := holdOf(e)
	if !ok {
		return true
	}
	i := h.index(id)
	switch {
	case down && i < 0:
		h.list = append(h.list, e)
	case !down && i < 0:
		return false
	case !down:
		h.list = append(h.list[:i], h.list[i+1:]...)
	}
	return true
}

// releases returns the events that let go of everything, newest press first.
func (h *held) releases() []Event {
	out := make([]Event, 0, len(h.list))
	for i := len(h.list) - 1; i >= 0; i-- {
		e := h.list[i]
		if e.Kind == KeyDown {
			e.Kind = KeyUp
		} else {
			e.Kind = ButtonUp
		}
		e.InPlace = true
		out = append(out, e)
	}
	return out
}

func isModifier(vk uint16) bool {
	switch vk {
	case vkShift, vkControl, vkMenu, vkLShift, vkRShift, vkLControl,
		vkRControl, vkLMenu, vkRMenu, vkLWin, vkRWin:
		return true
	}
	return false
}

// Sanitize makes a raw recording safe to replay. Releases without a matching
// press are dropped, modifiers that were only pressed to type the stop hotkey
// are removed, and anything else still held is released at the end.
func Sanitize(raw []Event, duration int64) []Event {
	var h held
	out := make([]Event, 0, len(raw))
	var lastX, lastY int32
	for _, e := range raw {
		if !h.apply(e) {
			continue
		}
		if e.Kind == Move || e.Kind == ButtonDown || e.Kind == ButtonUp {
			lastX, lastY = e.X, e.Y
		}
		out = append(out, e)
	}
	for _, r := range h.releases() {
		id, _, _ := holdOf(r)
		if r.Kind == KeyUp && isModifier(r.VK) {
			if trimmed, ok := trimTrailingPress(out, id); ok {
				out = trimmed
				continue
			}
		}
		r.T = duration
		r.InPlace = false
		if r.Kind == ButtonUp {
			r.X, r.Y = lastX, lastY
		}
		out = append(out, r)
	}
	return out
}

// trimTrailingPress removes the unreleased press of a modifier if no other key,
// click or scroll happened while it was down.
func trimTrailingPress(ev []Event, id holdID) ([]Event, bool) {
	first := -1
	for i := len(ev) - 1; i >= 0; i-- {
		other, down, ok := holdOf(ev[i])
		if ok && other == id {
			if !down {
				break
			}
			first = i
		}
	}
	if first < 0 {
		return ev, false
	}
	for _, e := range ev[first:] {
		if e.Kind == Wheel || e.Kind == HWheel || e.Kind == ButtonDown ||
			(e.Kind == KeyDown && !isModifier(e.VK)) {
			return ev, false
		}
	}
	out := ev[:first]
	for _, e := range ev[first:] {
		if other, _, ok := holdOf(e); ok && other == id {
			continue
		}
		out = append(out, e)
	}
	return out, true
}

// ------------------------------------------------------------------ playback

const minLoopTime = 20 * time.Millisecond // stops an endless loop from spinning

func scaled(us int64, speed float64) time.Duration {
	return time.Duration(float64(us) / speed * float64(time.Microsecond))
}

// Play replays m until it has run repeat times (0 = forever) or stop is closed.
// Whatever is still pressed when it ends is released.
func Play(m Macro, repeat int, speed float64, stop <-chan struct{}, send func(Event), onLoop func(int)) {
	if len(m.Events) == 0 || speed <= 0 {
		return
	}
	var h held
	release := func() {
		for _, e := range h.releases() {
			send(e)
		}
		h.list = h.list[:0]
	}
	defer release()

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	waitUntil := func(at time.Time) bool {
		select {
		case <-stop:
			return false
		default:
		}
		d := time.Until(at)
		if d <= 0 {
			return true
		}
		timer.Reset(d)
		select {
		case <-stop:
			return false
		case <-timer.C:
			return true
		}
	}

	total := max(m.Duration, m.Events[len(m.Events)-1].T)
	for loop := 1; repeat == 0 || loop <= repeat; loop++ {
		if onLoop != nil {
			onLoop(loop)
		}
		start := time.Now()
		for _, e := range m.Events {
			// Each event is timed from the loop start, so delays never add up.
			if !waitUntil(start.Add(scaled(e.T, speed))) {
				return
			}
			send(e)
			h.apply(e)
		}
		if loop == repeat {
			return
		}
		if !waitUntil(start.Add(max(scaled(total, speed), minLoopTime))) {
			return
		}
		release()
	}
}

// Normalize converts a pixel position to SendInput's 0..65535 range over the
// virtual desktop. Rounding up makes Windows land on the exact pixel.
func Normalize(p, origin, size int32) int32 {
	if size <= 0 {
		return 0
	}
	v := (int64(p-origin)*65536 + int64(size) - 1) / int64(size)
	return int32(min(max(v, 0), 65535))
}

// ------------------------------------------------------------------- hotkeys

// Modifier bits of a Hotkey.
const (
	ModCtrl uint8 = 1 << iota
	ModShift
	ModAlt
)

// Hotkey is a key plus optional modifiers.
type Hotkey struct {
	VK   uint16 `json:"vk"`
	Mods uint8  `json:"mods,omitempty"`
}

func (h Hotkey) String() string {
	s := ""
	if h.Mods&ModCtrl != 0 {
		s += "Ctrl+"
	}
	if h.Mods&ModShift != 0 {
		s += "Shift+"
	}
	if h.Mods&ModAlt != 0 {
		s += "Alt+"
	}
	return s + KeyName(h.VK)
}

var keyNames = map[uint16]string{
	0x08: "Backspace", 0x09: "Tab", 0x0D: "Enter", 0x13: "Pause",
	0x14: "Caps Lock", 0x1B: "Esc", 0x20: "Space", 0x21: "Page Up",
	0x22: "Page Down", 0x23: "End", 0x24: "Home", 0x25: "Left", 0x26: "Up",
	0x27: "Right", 0x28: "Down", 0x2C: "Print Screen", 0x2D: "Insert",
	0x2E: "Delete", 0x6A: "Num *", 0x6B: "Num +", 0x6D: "Num -",
	0x6E: "Num .", 0x6F: "Num /", 0x90: "Num Lock", 0x91: "Scroll Lock",
	0xBA: ";", 0xBB: "=", 0xBC: ",", 0xBD: "-", 0xBE: ".", 0xBF: "/",
	0xC0: "`", 0xDB: "[", 0xDC: "\\", 0xDD: "]", 0xDE: "'",
}

// KeyName returns a readable name for a virtual-key code.
func KeyName(vk uint16) string {
	switch {
	case vk >= 'A' && vk <= 'Z', vk >= '0' && vk <= '9':
		return string(rune(vk))
	case vk >= 0x70 && vk <= 0x87:
		return fmt.Sprintf("F%d", vk-0x6F)
	case vk >= 0x60 && vk <= 0x69:
		return fmt.Sprintf("Num %d", vk-0x60)
	}
	if n, ok := keyNames[vk]; ok {
		return n
	}
	return fmt.Sprintf("Key 0x%02X", vk)
}

// Action is what a key press asks the program to do.
type Action int

const (
	NoAction Action = iota
	ToggleRecord
	TogglePlay
	Captured // a new hotkey was chosen
	CaptureCancelled
)

// Keys watches physical key presses and recognises the hotkeys.
type Keys struct {
	Record, Play Hotkey
	Capturing    bool // waiting for the user to choose a new hotkey
	Typing       bool // a number is being typed into the window

	mods    map[uint16]bool
	swallow map[uint16]bool
}

// Mods returns the modifier bits currently held.
func (k *Keys) Mods() uint8 {
	var m uint8
	for vk := range k.mods {
		switch vk {
		case vkControl, vkLControl, vkRControl:
			m |= ModCtrl
		case vkShift, vkLShift, vkRShift:
			m |= ModShift
		case vkMenu, vkLMenu, vkRMenu:
			m |= ModAlt
		}
	}
	return m
}

// DropStale forgets modifiers whose release was never seen (for example after
// the Ctrl+Alt+Del screen).
func (k *Keys) DropStale(isDown func(uint16) bool) {
	for vk := range k.mods {
		if !isDown(vk) {
			delete(k.mods, vk)
		}
	}
}

// Feed handles one key event. When swallow is true the key belongs to this
// program: other apps and the recording must not see it.
func (k *Keys) Feed(vk uint16, down bool) (act Action, chosen Hotkey, swallow bool) {
	if k.mods == nil {
		k.mods, k.swallow = map[uint16]bool{}, map[uint16]bool{}
	}
	if isModifier(vk) {
		if down {
			k.mods[vk] = true
		} else {
			delete(k.mods, vk)
		}
		return NoAction, Hotkey{}, false
	}
	if !down {
		if k.swallow[vk] {
			delete(k.swallow, vk)
			return NoAction, Hotkey{}, true
		}
		return NoAction, Hotkey{}, false
	}
	if k.swallow[vk] { // auto-repeat
		return NoAction, Hotkey{}, true
	}
	hk := Hotkey{vk, k.Mods()}
	// A digit bound as a hotkey must still be typeable into the speed box.
	if k.Typing && isTypingKey(vk) && hk.Mods&(ModCtrl|ModAlt) == 0 {
		return NoAction, Hotkey{}, false
	}
	switch {
	case k.Capturing:
		k.Capturing = false
		act, chosen = Captured, hk
		if vk == vkEscape && hk.Mods == 0 {
			act = CaptureCancelled
		}
	case hk == k.Record:
		act = ToggleRecord
	case hk == k.Play:
		act = TogglePlay
	default:
		return NoAction, Hotkey{}, false
	}
	k.swallow[vk] = true
	return act, chosen, true
}

func isTypingKey(vk uint16) bool {
	switch {
	case vk >= '0' && vk <= '9', vk >= 0x60 && vk <= 0x69: // top row, numpad
		return true
	}
	switch vk {
	case 0x08, 0x0D, vkEscape, 0x6E, 0xBC, 0xBE: // backspace, enter, esc, separators
		return true
	}
	return false
}

// --------------------------------------------------------------------- speed

const (
	minSpeed = 0.1
	maxSpeed = 100.0
)

// limitSpeed rounds to two decimals and keeps the value in range.
func limitSpeed(v float64) float64 {
	return min(max(math.Round(v*100)/100, minSpeed), maxSpeed)
}

func formatSpeed(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// TypeSpeed applies one typed character to the speed box. A comma works as the
// decimal separator too. Anything that would not make a number is ignored.
func TypeSpeed(text string, r rune) string {
	const backspace = 8
	if r == ',' {
		r = '.'
	}
	dot := strings.IndexByte(text, '.')
	switch {
	case r == backspace:
		if text != "" {
			return text[:len(text)-1]
		}
	case len(text) >= 6:
	case r == '.' && dot < 0:
		return text + "."
	case r >= '0' && r <= '9' && (dot < 0 || len(text)-dot <= 2):
		return text + string(r)
	}
	return text
}

// ParseSpeed reads the speed box. ok is false if it holds no number; limited is
// true if the number had to be brought into range.
func ParseSpeed(text string) (v float64, ok, limited bool) {
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false, false
	}
	return limitSpeed(n), true, n < minSpeed || n > maxSpeed
}

// NudgeSpeed changes the speed by hundredths (mouse wheel).
func NudgeSpeed(s float64, steps int) float64 {
	return limitSpeed(s + float64(steps)*0.01)
}

// ------------------------------------------------------------------ settings

// Settings are remembered between runs.
type Settings struct {
	Record Hotkey  `json:"record"`
	Play   Hotkey  `json:"play"`
	Repeat int     `json:"repeat"` // 0 = until stopped
	Speed  float64 `json:"speed"`
}

// speeds are the stops of the - and + buttons.
var speeds = []float64{minSpeed, 0.25, 0.5, 1, 1.5, 2, 3, 5, 10, 20, 50, maxSpeed}

const maxRepeat = 9999

// DefaultSettings is used on the first run.
func DefaultSettings() Settings {
	return Settings{Record: Hotkey{VK: vkF8}, Play: Hotkey{VK: vkF9}, Repeat: 1, Speed: 1}
}

func (s Settings) valid() bool {
	okKey := func(h Hotkey) bool { return h.VK != 0 && !isModifier(h.VK) && h.Mods < 8 }
	okSpeed := s.Speed >= minSpeed && s.Speed <= maxSpeed
	return okKey(s.Record) && okKey(s.Play) && s.Record != s.Play &&
		s.Repeat >= 0 && s.Repeat <= maxRepeat && okSpeed
}

// LoadSettings returns the saved settings, or the defaults if unusable.
func LoadSettings(path string) Settings {
	s := DefaultSettings()
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &s) != nil || !s.valid() {
		return DefaultSettings()
	}
	return s
}

// SaveSettings writes the settings file, creating its folder.
func SaveSettings(path string, s Settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// StepRepeat moves the repeat count up or down; larger numbers move faster.
func StepRepeat(r, dir int) int {
	ref := r
	if dir < 0 {
		ref = r - 1
	}
	step := 1
	switch {
	case ref >= 1000:
		step = 500
	case ref >= 100:
		step = 50
	case ref >= 50:
		step = 10
	case ref >= 10:
		step = 5
	}
	return min(max(r+dir*step, 0), maxRepeat)
}

// StepSpeed moves to the next stop above or below, from any typed value.
func StepSpeed(s float64, dir int) float64 {
	if dir > 0 {
		for _, v := range speeds {
			if v > s {
				return v
			}
		}
		return maxSpeed
	}
	for i := len(speeds) - 1; i >= 0; i-- {
		if speeds[i] < s {
			return speeds[i]
		}
	}
	return minSpeed
}

// --------------------------------------------------------------- macro files

type macroFile struct {
	Format   string  `json:"format"`
	Duration int64   `json:"duration"`
	Events   []Event `json:"events"`
}

const (
	macroFormat = "RecRe/1"
	oldFormat   = "MacroRepeater/1" // the program's earlier name
	maxMicros   = int64(24 * time.Hour / time.Microsecond)
)

// EncodeMacro turns a macro into the file format.
func EncodeMacro(m Macro) ([]byte, error) {
	return json.Marshal(macroFile{macroFormat, m.Duration, m.Events})
}

// DecodeMacro reads and checks a macro file.
func DecodeMacro(b []byte) (Macro, error) {
	var f macroFile
	if err := json.Unmarshal(b, &f); err != nil {
		return Macro{}, err
	}
	if (f.Format != macroFormat && f.Format != oldFormat) || len(f.Events) == 0 || f.Duration < 0 || f.Duration > maxMicros {
		return Macro{}, errors.New("not a RecRe file")
	}
	var last int64
	for _, e := range f.Events {
		badButton := (e.Kind == ButtonDown || e.Kind == ButtonUp) && (e.Btn < BtnLeft || e.Btn > BtnX2)
		if e.Kind < Move || e.Kind > KeyUp || badButton || e.T < last || e.T > maxMicros {
			return Macro{}, errors.New("damaged macro file")
		}
		last = e.T
	}
	return Macro{Duration: max(f.Duration, last), Events: f.Events}, nil
}
