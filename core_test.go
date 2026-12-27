package main

import (
	"path/filepath"
	"testing"
	"time"
)

func key(t int64, k Kind, vk uint16) Event { return Event{T: t, Kind: k, VK: vk} }

func TestSanitizeDropsHotkeyModifierAndStrayReleases(t *testing.T) {
	got := Sanitize([]Event{
		key(1, KeyUp, vkF8), // released after recording started
		key(2, KeyDown, 'A'),
		key(3, KeyUp, 'A'),
		key(4, KeyDown, vkLControl), // start of Ctrl+F8 (stop)
		key(5, KeyDown, vkLControl), // auto-repeat
		{T: 6, Kind: Move, X: 5, Y: 6},
	}, 10)
	if len(got) != 3 || got[0].VK != 'A' || got[1].VK != 'A' || got[2].Kind != Move {
		t.Fatalf("got %+v", got)
	}
}

func TestSanitizeReleasesWhatWasUsed(t *testing.T) {
	got := Sanitize([]Event{
		key(1, KeyDown, vkLShift),
		key(2, KeyDown, 'A'),
		{T: 3, Kind: ButtonDown, Btn: BtnLeft, X: 1, Y: 1},
		{T: 4, Kind: Move, X: 9, Y: 9},
	}, 10)
	if len(got) != 7 {
		t.Fatalf("want 3 releases added, got %+v", got)
	}
	for _, e := range got[4:] {
		if (e.Kind != KeyUp && e.Kind != ButtonUp) || e.T != 10 || e.InPlace {
			t.Fatalf("bad release %+v", e)
		}
		if e.Kind == ButtonUp && (e.X != 9 || e.Y != 9) {
			t.Fatalf("button should be released where the mouse ended: %+v", e)
		}
	}
}

func run(m Macro, repeat int, speed float64, stopAfter int) (sent []Event, loops int) {
	stop := make(chan struct{})
	Play(m, repeat, speed, stop, func(e Event) {
		sent = append(sent, e)
		if len(sent) == stopAfter {
			close(stop)
		}
	}, func(n int) { loops = n })
	return
}

func TestPlayRepeatsAndKeepsTiming(t *testing.T) {
	m := Macro{Duration: 60_000, Events: []Event{key(0, KeyDown, 'A'), key(40_000, KeyUp, 'A')}}
	start := time.Now()
	sent, loops := run(m, 3, 1, 0)
	took := time.Since(start)
	if len(sent) != 6 || loops != 3 {
		t.Fatalf("sent %d events in %d loops", len(sent), loops)
	}
	// two full loops of 60 ms plus 40 ms of the last one
	if took < 160*time.Millisecond || took > 400*time.Millisecond {
		t.Fatalf("took %v", took)
	}
	start = time.Now()
	run(m, 3, 10, 0)
	if time.Since(start) > 120*time.Millisecond {
		t.Fatal("speed was ignored")
	}
}

func TestStopReleasesHeldInput(t *testing.T) {
	m := Macro{Duration: 10_000_000, Events: []Event{
		key(0, KeyDown, vkLShift),
		{T: 1, Kind: ButtonDown, Btn: BtnLeft, X: 3, Y: 4},
		key(9_000_000, KeyUp, vkLShift),
	}}
	start := time.Now()
	sent, _ := run(m, 0, 1, 2)
	if time.Since(start) > time.Second {
		t.Fatal("stop was slow")
	}
	if len(sent) != 4 || sent[2].Kind != ButtonUp || !sent[2].InPlace || sent[3].Kind != KeyUp {
		t.Fatalf("got %+v", sent)
	}
}

func TestEndlessLoopCanBeStopped(t *testing.T) {
	sent, loops := run(Macro{Events: []Event{{Kind: Move}}}, 0, 1, 5)
	if len(sent) != 5 || loops != 5 {
		t.Fatalf("%d events, %d loops", len(sent), loops)
	}
}

func TestNormalizeHitsExactPixel(t *testing.T) {
	// Windows maps the value back with (v * size) >> 16.
	for _, size := range []int32{800, 1366, 1920, 2560, 3840, 7680, 11520} {
		for p := int32(0); p < size; p++ {
			v := Normalize(p-1920, -1920, size)
			if back := int32(int64(v) * int64(size) >> 16); back != p {
				t.Fatalf("size %d pixel %d came back as %d", size, p, back)
			}
		}
	}
	if Normalize(-5, 0, 100) != 0 || Normalize(500, 0, 100) != 65535 {
		t.Fatal("not clamped")
	}
}

func TestHotkeys(t *testing.T) {
	k := Keys{Record: Hotkey{VK: vkF8}, Play: Hotkey{VK: 'P', Mods: ModCtrl}}
	feed := func(vk uint16, down bool, act Action, swallow bool) Hotkey {
		t.Helper()
		a, hk, s := k.Feed(vk, down)
		if a != act || s != swallow {
			t.Fatalf("key %#x down=%v: action %d swallow %v", vk, down, a, s)
		}
		return hk
	}
	feed(vkF8, true, ToggleRecord, true)
	feed(vkF8, true, NoAction, true) // held: no second toggle
	feed(vkF8, false, NoAction, true)
	feed('P', true, NoAction, false) // needs Ctrl
	feed('P', false, NoAction, false)
	feed(vkLControl, true, NoAction, false)
	feed('P', true, TogglePlay, true)
	feed('P', false, NoAction, true)

	k.Capturing = true
	feed(vkLShift, true, NoAction, false)
	hk := feed('R', true, Captured, true)
	if hk.String() != "Ctrl+Shift+R" {
		t.Fatal(hk.String())
	}
	feed('R', false, NoAction, true)
	k.DropStale(func(uint16) bool { return false })
	k.Capturing = true
	feed(vkEscape, true, CaptureCancelled, true)
}

func TestSettingsAndFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	if LoadSettings(path) != DefaultSettings() {
		t.Fatal("missing file should give defaults")
	}
	s := Settings{Record: Hotkey{VK: 'R', Mods: ModAlt}, Play: Hotkey{VK: vkF9}, Repeat: 0, Speed: 2}
	if err := SaveSettings(path, s); err != nil || LoadSettings(path) != s {
		t.Fatal("settings did not round trip", err)
	}

	m := Macro{Duration: 50, Events: []Event{key(1, KeyDown, 'A'), {T: 2, Kind: Wheel, Delta: -120, X: -7}}}
	b, _ := EncodeMacro(m)
	got, err := DecodeMacro(b)
	if err != nil || got.Duration != 50 || len(got.Events) != 2 || got.Events[1] != m.Events[1] {
		t.Fatal("macro did not round trip", err, got)
	}
	for _, bad := range []string{"", "{}", `{"format":"RecRe/1","duration":1,"events":[{"t":0,"k":99}]}`,
		`{"format":"RecRe/1","duration":1,"events":[{"t":5,"k":1},{"t":1,"k":1}]}`} {
		if _, err := DecodeMacro([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestSteppers(t *testing.T) {
	r := 0
	for i := 0; i < 200; i++ {
		up := StepRepeat(r, 1)
		if up < maxRepeat && StepRepeat(up, -1) != r {
			t.Fatalf("stepping up from %d to %d does not reverse", r, up)
		}
		r = up
	}
	if r != maxRepeat || StepRepeat(0, -1) != 0 {
		t.Fatal(r)
	}
	for _, c := range [][3]float64{{1, -1, 0.5}, {1.23, 1, 1.5}, {1.23, -1, 1}, {100, 1, 100}, {0.1, -1, 0.1}, {42, 1, 50}} {
		if got := StepSpeed(c[0], int(c[1])); got != c[2] {
			t.Fatal("step speed", c, got)
		}
	}
}

func TestTypedSpeed(t *testing.T) {
	typed := func(keys string) (text string) {
		for _, r := range keys {
			text = TypeSpeed(text, r)
		}
		return
	}
	for keys, want := range map[string]string{
		"1.23": "1.23", "1,23": "1.23", "1.2.3": "1.23", "1.239": "1.23",
		"abc2x": "2", "15\b": "1", "\b": "", "1234567": "123456",
	} {
		if got := typed(keys); got != want {
			t.Errorf("typing %q gave %q, want %q", keys, got, want)
		}
	}
	for text, want := range map[string]float64{"1.23": 1.23, "2.": 2, ".5": 0.5, "0": 0.1, "999": 100} {
		v, ok, limited := ParseSpeed(text)
		if !ok || v != want || limited != (text == "0" || text == "999") {
			t.Error("parse", text, v, ok, limited)
		}
	}
	for _, text := range []string{"", "."} {
		if _, ok, _ := ParseSpeed(text); ok {
			t.Error("accepted", text)
		}
	}
	if NudgeSpeed(1.22, 1) != 1.23 || NudgeSpeed(0.1, -1) != 0.1 || formatSpeed(NudgeSpeed(1, 23)) != "1.23" {
		t.Error("nudge")
	}
}

func TestCustomSpeedIsSavedAndOldFilesOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := DefaultSettings()
	s.Speed = 1.23
	if err := SaveSettings(path, s); err != nil || LoadSettings(path).Speed != 1.23 {
		t.Fatal("custom speed lost", err)
	}
	old := `{"format":"MacroRepeater/1","duration":1,"events":[{"t":0,"k":1}]}`
	if _, err := DecodeMacro([]byte(old)); err != nil {
		t.Fatal("recordings from the earlier version must open", err)
	}
}

func TestDigitHotkeyCanStillBeTyped(t *testing.T) {
	k := Keys{Record: Hotkey{VK: '1'}, Play: Hotkey{VK: vkF9}, Typing: true}
	if act, _, swallow := k.Feed('1', true); act != NoAction || swallow {
		t.Fatal("digit was taken as a hotkey while typing")
	}
	k.Feed('1', false)
	if act, _, _ := k.Feed(vkF9, true); act != TogglePlay {
		t.Fatal("other hotkeys should keep working")
	}
}

func TestControlsDoNotOverlapAndDisableProperly(t *testing.T) {
	s := layout(View{Settings: DefaultSettings()})
	for i, a := range s.hits {
		if a.x < 0 || a.y < 0 || a.x+a.w > uiW || a.y+a.h > uiH {
			t.Fatal("outside window", a.id)
		}
		for _, b := range s.hits[i+1:] {
			if a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h {
				t.Fatal("overlap", a.id, b.id)
			}
		}
	}
	if s.at(100, 200) != hRecord || s.at(300, 200) != hNone {
		t.Fatal("Play must be disabled with nothing recorded")
	}
	busy := layout(View{Mode: Playing, Settings: DefaultSettings(), Count: 3})
	for _, h := range busy.hits {
		if h.enabled != (h.id == hPlay) {
			t.Fatal("only Stop should work during playback", h.id)
		}
	}
}
