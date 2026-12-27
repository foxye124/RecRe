// Layout and shape drawing for the dark interface. It produces plain pixels and
// text positions, so it does not depend on Windows.
package main

import (
	"fmt"
	"math"
	"strconv"
)

// Window size in logical (96 DPI) pixels.
const (
	uiW = 420
	uiH = 562
)

// Palette, 0xRRGGBB.
const (
	cBack   = 0x0F1115
	cCard   = 0x181B21
	cLine   = 0x282D37
	cText   = 0xE9EBF0
	cMuted  = 0x9198A8
	cButton = 0x222731
	cHover  = 0x2D3340
	cDown   = 0x1B1F27
	cRed    = 0xFF4D5E
	cGreen  = 0x3DD68C
	cBlue   = 0x5B9DFF
)

// HitID names a clickable area.
type HitID int

const (
	hNone HitID = iota
	hRecord
	hPlay
	hRepeatDown
	hRepeatUp
	hSpeedDown
	hSpeedUp
	hBindRecord
	hBindPlay
	hSpeedValue
	hOpen
	hSave
	hClear
)

// Mode is what the program is doing.
type Mode int

const (
	Idle Mode = iota
	Recording
	Playing
)

// View is everything the interface shows.
type View struct {
	Mode           Mode
	Settings       Settings
	Count          int
	Duration       int64 // microseconds
	Loop           int
	Capturing      HitID // hBindRecord, hBindPlay or hNone
	Notice         string
	Typing         bool   // the speed box is open
	Input          string // what has been typed into it
	Hover, Pressed HitID
}

type shape struct {
	x, y, w, h, r float64
	color         uint32
	triangle      bool // right-pointing "play" triangle inside x,y,w,h
}

const (
	alignLeft = iota
	alignCenter
	alignRight
)

type label struct {
	x, y, w, h int
	s          string
	size       int
	bold       bool
	color      uint32
	align      int
}

type hit struct {
	id         HitID
	x, y, w, h int
	enabled    bool
}

type scene struct {
	shapes []shape
	labels []label
	hits   []hit
}

// at returns the enabled control under a logical point.
func (s *scene) at(x, y int) HitID {
	for _, h := range s.hits {
		if h.enabled && x >= h.x && x < h.x+h.w && y >= h.y && y < h.y+h.h {
			return h.id
		}
	}
	return hNone
}

func (s *scene) rect(x, y, w, h, r int, c uint32) {
	s.shapes = append(s.shapes, shape{x: float64(x), y: float64(y), w: float64(w), h: float64(h), r: float64(r), color: c})
}

func (s *scene) dot(cx, cy, d int, c uint32) {
	s.rect(cx-d/2, cy-d/2, d, d, d/2, c)
}

func (s *scene) text(x, y, w, h int, str string, size int, bold bool, c uint32, align int) {
	s.labels = append(s.labels, label{x, y, w, h, str, size, bold, c, align})
}

func (s *scene) card(x, y, w, h int) {
	s.rect(x, y, w, h, 12, cLine)
	s.rect(x+1, y+1, w-2, h-2, 11, cCard)
}

func mix(a, b uint32, t float64) uint32 {
	ch := func(shift uint) uint32 {
		x, y := float64(a>>shift&0xFF), float64(b>>shift&0xFF)
		return uint32(x+(y-x)*t+0.5) << shift
	}
	return ch(16) | ch(8) | ch(0)
}

// button draws the background of a clickable control and returns the text
// colour to use on it.
func (s *scene) button(v View, id HitID, x, y, w, h int, enabled bool, border uint32) uint32 {
	s.hits = append(s.hits, hit{id, x, y, w, h, enabled})
	fill, fg := uint32(cButton), uint32(cText)
	switch {
	case !enabled:
		fill, fg = mix(cButton, cCard, 0.6), mix(cMuted, cCard, 0.4)
		border = mix(cLine, cCard, 0.4)
	case v.Pressed == id && v.Hover == id:
		fill = cDown
	case v.Hover == id:
		fill = cHover
	}
	s.rect(x, y, w, h, 9, border)
	s.rect(x+1, y+1, w-2, h-2, 8, fill)
	return fg
}

func clock(us int64) string {
	t := us / 100000 // tenths of a second
	if t >= 36000 {
		return fmt.Sprintf("%d:%02d:%02d", t/36000, t/600%60, t/10%60)
	}
	return fmt.Sprintf("%02d:%02d.%d", t/600, t/10%60, t%10)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func status(v View) (title, detail string, color uint32) {
	switch v.Mode {
	case Recording:
		return "Recording", fmt.Sprintf("%s  ·  %s  ·  %s to stop",
			plural(v.Count, "event"), clock(v.Duration), v.Settings.Record), cRed
	case Playing:
		of := "∞"
		if v.Settings.Repeat > 0 {
			of = strconv.Itoa(v.Settings.Repeat)
		}
		return "Playing", fmt.Sprintf("Loop %d of %s  ·  %s to stop", v.Loop, of, v.Settings.Play), cGreen
	}
	title, color = "Ready", cBlue
	switch {
	case v.Capturing != hNone:
		detail = "Press a new key or combination  ·  Esc cancels"
	case v.Typing:
		detail = fmt.Sprintf("Type %s to %s  ·  Enter applies  ·  Esc cancels",
			formatSpeed(minSpeed), formatSpeed(maxSpeed))
	case v.Notice != "":
		detail = v.Notice
	case v.Count == 0:
		detail = fmt.Sprintf("Press %s to start recording", v.Settings.Record)
	default:
		detail = fmt.Sprintf("%s  ·  %s recorded", plural(v.Count, "event"), clock(v.Duration))
	}
	return title, detail, color
}

// layout describes the whole window for the given state.
func layout(v View) *scene {
	s := &scene{}
	s.rect(0, 0, uiW, uiH, 0, cBack)

	// Header with a small version of the app icon.
	s.rect(20, 18, 42, 42, 11, cLine)
	s.rect(21, 19, 40, 40, 10, cCard)
	s.dot(41, 39, 24, cText)
	s.dot(41, 39, 18, cCard)
	s.dot(41, 39, 10, cRed)
	s.text(74, 17, 320, 26, "RecRe", 20, true, cText, alignLeft)
	s.text(74, 43, 326, 18, "Record mouse and keyboard, then replay it", 13, false, cMuted, alignLeft)

	// Status.
	title, detail, color := status(v)
	s.card(20, 76, 380, 76)
	s.dot(42, 102, 20, mix(cCard, color, 0.25))
	s.dot(42, 102, 10, color)
	s.text(62, 88, 322, 28, title, 20, true, cText, alignLeft)
	s.text(62, 119, 326, 20, detail, 13, false, cMuted, alignLeft)

	idle := v.Mode == Idle

	// Record / Play.
	border := uint32(cLine)
	if v.Mode == Recording {
		border = cRed
	}
	fg := s.button(v, hRecord, 20, 164, 184, 96, v.Mode != Playing, border)
	red := uint32(cRed)
	if v.Mode == Playing {
		red = mix(cRed, cCard, 0.65)
	}
	name := "Record"
	if v.Mode == Recording {
		name = "Stop"
		s.rect(104, 182, 16, 16, 3, red)
	} else {
		s.dot(112, 190, 18, red)
	}
	s.text(20, 206, 184, 24, name, 16, true, fg, alignCenter)
	s.text(20, 232, 184, 18, v.Settings.Record.String(), 12, false, cMuted, alignCenter)

	canPlay := v.Mode == Playing || (idle && v.Count > 0)
	border = cLine
	if v.Mode == Playing {
		border = cGreen
	}
	fg = s.button(v, hPlay, 216, 164, 184, 96, canPlay, border)
	green := uint32(cGreen)
	if !canPlay {
		green = mix(cGreen, cCard, 0.65)
	}
	name = "Play"
	if v.Mode == Playing {
		name = "Stop"
		s.rect(300, 182, 16, 16, 3, green)
	} else {
		s.shapes = append(s.shapes, shape{x: 301, y: 180, w: 17, h: 20, color: green, triangle: true})
	}
	s.text(216, 206, 184, 24, name, 16, true, fg, alignCenter)
	s.text(216, 232, 184, 18, v.Settings.Play.String(), 12, false, cMuted, alignCenter)

	// Repeat and speed.
	s.card(20, 272, 380, 104)
	stepper := func(y int, title, value string, down, up HitID, canDown, canUp bool) {
		s.text(36, y, 188, 36, title, 14, false, cText, alignLeft)
		c := s.button(v, down, 228, y, 40, 36, idle && canDown, cLine)
		s.text(228, y-1, 40, 36, "−", 18, false, c, alignCenter)
		if up != hSpeedUp {
			s.text(268, y, 80, 36, value, 15, true, cText, alignCenter)
		} else { // the speed is a box that can be typed into
			border, str := uint32(cLine), value
			if v.Typing {
				border = cBlue
				if v.Input != "" {
					str = v.Input + "|"
				}
			}
			c := s.button(v, hSpeedValue, 272, y, 72, 36, idle, border)
			if v.Typing && v.Input == "" {
				c = cMuted
			}
			s.text(274, y, 68, 36, str, 15, true, c, alignCenter)
		}
		c = s.button(v, up, 348, y, 40, 36, idle && canUp, cLine)
		s.text(348, y-1, 40, 36, "+", 18, false, c, alignCenter)
	}
	repeat := "∞"
	if v.Settings.Repeat > 0 {
		repeat = strconv.Itoa(v.Settings.Repeat) + "×"
	}
	stepper(284, "Repeat  (∞ = until stopped)", repeat, hRepeatDown, hRepeatUp,
		v.Settings.Repeat > 0, v.Settings.Repeat < maxRepeat)
	stepper(328, "Speed  (click value to type)", formatSpeed(v.Settings.Speed)+"×",
		hSpeedDown, hSpeedUp, v.Settings.Speed > speeds[0], v.Settings.Speed < speeds[len(speeds)-1])

	// Hotkeys.
	s.card(20, 388, 380, 104)
	bind := func(y int, title string, id HitID, key Hotkey) {
		s.text(36, y, 168, 36, title, 14, false, cText, alignLeft)
		border, str := uint32(cLine), key.String()
		if v.Capturing == id {
			border, str = cBlue, "Press a key…"
		}
		c := s.button(v, id, 208, y, 180, 36, idle, border)
		s.text(212, y, 172, 36, str, 13, true, c, alignCenter)
	}
	bind(400, "Record start / stop", hBindRecord, v.Settings.Record)
	bind(444, "Play start / stop", hBindPlay, v.Settings.Play)

	// File actions.
	file := func(x int, id HitID, str string, enabled bool) {
		c := s.button(v, id, x, 506, 120, 38, enabled, cLine)
		s.text(x, 506, 120, 38, str, 14, false, c, alignCenter)
	}
	file(20, hOpen, "Open…", idle)
	file(150, hSave, "Save…", idle && v.Count > 0)
	file(280, hClear, "Clear", idle && v.Count > 0)
	return s
}

// ---------------------------------------------------------------- rasterizer

// canvas is a top-down 0x00RRGGBB pixel buffer.
type canvas struct {
	pix  []uint32
	w, h int
}

func (c *canvas) blend(x, y int, color uint32, a float64) {
	if a <= 0 {
		return
	}
	i := y*c.w + x
	if a >= 1 {
		c.pix[i] = color
		return
	}
	c.pix[i] = mix(c.pix[i]&0xFFFFFF, color, a)
}

func (c *canvas) bounds(x, y, w, h float64) (x0, y0, x1, y1 int) {
	return max(int(math.Floor(x)), 0), max(int(math.Floor(y)), 0),
		min(int(math.Ceil(x+w)), c.w), min(int(math.Ceil(y+h)), c.h)
}

// roundRect fills an anti-aliased rounded rectangle.
func (c *canvas) roundRect(x, y, w, h, r float64, color uint32) {
	x0, y0, x1, y1 := c.bounds(x, y, w, h)
	cx, cy := x+w/2, y+h/2
	for py := y0; py < y1; py++ {
		qy := math.Abs(float64(py)+0.5-cy) - (h/2 - r)
		for px := x0; px < x1; px++ {
			qx := math.Abs(float64(px)+0.5-cx) - (w/2 - r)
			d := math.Min(math.Max(qx, qy), 0) - r
			if qx > 0 || qy > 0 {
				d = math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) - r
			}
			c.blend(px, py, color, 0.5-d)
		}
	}
}

// triangle fills a right-pointing triangle using 4×4 supersampling.
func (c *canvas) triangle(x, y, w, h float64, color uint32) {
	x0, y0, x1, y1 := c.bounds(x, y, w, h)
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			n := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					u := (float64(px) + (float64(sx)+0.5)/4 - x) / w
					v := (float64(py) + (float64(sy)+0.5)/4 - y) / h
					if u >= 0 && math.Abs(v-0.5) <= (1-u)/2 {
						n++
					}
				}
			}
			c.blend(px, py, color, float64(n)/16)
		}
	}
}

func (c *canvas) draw(s *scene, scale float64) {
	for _, p := range s.shapes {
		if p.triangle {
			c.triangle(p.x*scale, p.y*scale, p.w*scale, p.h*scale, p.color)
		} else {
			c.roundRect(p.x*scale, p.y*scale, p.w*scale, p.h*scale, p.r*scale, p.color)
		}
	}
}
