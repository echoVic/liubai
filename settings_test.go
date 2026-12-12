package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"liubai/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func newSettingsTester(t *testing.T, sw *settingsWindow, width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(sw.view, width, height)
	t.Cleanup(func() {
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked signal reads: %v", u)
		}
		if e := tt.StaticEffects(); len(e) > 0 {
			t.Errorf("static effects: %v", e)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Errorf("owned signal writes: %v", w)
		}
	})
	return tt
}

func TestAppearanceChangesPreserveOtherPreferences(t *testing.T) {
	root := t.TempDir()
	w, err := openWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	d := &Desktop{w: w}
	before := w.State().Appearance
	before.Layout, before.Source, before.SidebarDocked = "split", true, true
	if err := w.Appearance(before); err != nil {
		t.Fatal(err)
	}
	theme, auto := "moon", "off"
	got, err := d.UpdateAppearance(AppearanceChange{Theme: &theme, Auto: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if got.Theme != "moon" || got.Layout != "split" || !got.Source || !got.SidebarDocked {
		t.Fatalf("settings replaced editor preferences: %+v", got)
	}
	source := false
	got, err = d.UpdateAppearance(AppearanceChange{Source: &source})
	if err != nil || got.Source || got.Theme != "moon" {
		t.Fatalf("editor replaced settings: %+v, %v", got, err)
	}
	reopened, err := openWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.State().Appearance != got {
		t.Fatal("appearance changes were not persisted")
	}
}

func TestInvalidAppearanceChangeKeepsSavedPreferences(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Desktop{w: w}
	before := w.State().Appearance
	font := 100
	if _, err := d.UpdateAppearance(AppearanceChange{FontSize: &font}); err == nil {
		t.Fatal("accepted invalid font size")
	}
	if w.State().Appearance != before {
		t.Fatal("invalid change modified preferences")
	}
	// A failed save must leave the in-memory value unchanged too.
	if err := w.Appearance(before); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(w.root, "workspace.json"), filepath.Join(w.root, "saved-index.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(w.root, "workspace.json"), 0700); err != nil {
		t.Fatal(err)
	}
	theme := "moon"
	if _, err := d.UpdateAppearance(AppearanceChange{Theme: &theme}); err == nil {
		t.Fatal("expected save failure")
	}
	if w.State().Appearance != before {
		t.Fatal("failed save modified preferences")
	}
}

func TestSettingsTabsAndThemeSelection(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	s := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, s, 720, 590)
	for _, name := range []string{"Dawn", "Paper", "Warm", "Lamplight", "Ink", "Moonlight", "Mist", "Lotus", "Harvest", "Moon White", "Indigo"} {
		if !tt.HasText(name) {
			t.Fatalf("theme card %q is not visible: %q", name, tt.Texts())
		}
	}
	if err := tt.Click("Indigo"); err != nil {
		t.Fatal(err)
	}
	if w.State().Appearance.Theme != "indigo" {
		t.Fatalf("theme picker failed: %+v, %q", w.State().Appearance, tt.Texts())
	}
	tt.Key(0, ui.KeyHome)
	if w.State().Appearance.Theme != "dawn" {
		t.Fatal("theme cards must support keyboard navigation across both series")
	}
	if err := tt.Click("Quick Note"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Enable Quick Note"); err != nil {
		t.Fatal(err)
	}
	if w.State().Capture.Enabled {
		t.Fatal("switch did not save Quick Note preference")
	}
	if err := tt.Click("Language"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("English") {
		t.Fatalf("language preference was not shown: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyHome)
	if s.tab.Peek() != 0 || !tt.HasText("Font Size") {
		t.Fatal("tab keyboard navigation failed")
	}
}

func TestSettingsFooterOffersFeedbackLink(t *testing.T) {
	for _, tc := range []struct{ locale, label string }{
		{"zh-Hans", "问题反馈…"},
		{"en", "Report an Issue…"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			w, err := openWorkspace(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w.localePreference = tc.locale
			s := &settingsWindow{desktop: &Desktop{w: w}}
			tt := newSettingsTester(t, s, 720, 760)
			// The footer keeps the hint that was there, beside the new link.
			if hint := s.text("fChangesApplyImmediatelyYourDocumentAndEditingPositionAre"); !tt.HasText(hint) {
				t.Fatalf("settings footer lost its hint %q: %q", hint, tt.Texts())
			}
			if !tt.HasText(tc.label) {
				t.Fatalf("settings has no feedback link %q: %q", tc.label, tt.Texts())
			}
			// The link sits in the right half of the footer, inside the window.
			r, ok := tt.Find(tc.label)
			if !ok || r.W <= 0 || r.H <= 0 || r.X < 360 || r.X+r.W > 696 || r.Y+r.H > 760 {
				t.Fatalf("feedback link is not right-aligned in the footer: %+v (found %v)", r, ok)
			}
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			if got := tt.OpenedURLs(); len(got) != 1 || got[0] != feedbackURL {
				t.Fatalf("feedback link opened %v, want %q", got, feedbackURL)
			}
		})
	}
}

func TestSettingsShortcutRecordsAndCancels(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	s := &settingsWindow{desktop: &Desktop{w: w}}
	s.open("capture")
	tt := newSettingsTester(t, s, 640, 560)
	if err := tt.Click(displaySettingsShortcut(w.State().Capture.Shortcut)); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyK)
	if w.State().Capture.Shortcut != "Ctrl+Alt+K" {
		t.Fatalf("shortcut = %q", w.State().Capture.Shortcut)
	}
	if err := tt.Click(displaySettingsShortcut("Ctrl+Alt+K")); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	if s.recording.Peek() || w.State().Capture.Shortcut != "Ctrl+Alt+K" {
		t.Fatal("Escape must cancel recording and retain the shortcut")
	}
}

func TestSettingsStopsAutomaticSwitchingAtDisplayedTheme(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Auto = "system"
	s := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, s, 720, 1080)
	tt.SetDark(true)
	if err := tt.Click("Off"); err != nil {
		t.Fatal(err)
	}
	got := w.State().Appearance
	if got.Auto != "off" || got.Theme != "ink" {
		t.Fatalf("stopping automation changed the displayed theme: %+v", got)
	}
}

func TestSelectingDisplayedThemeStopsAutomation(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Auto = "system"
	s := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, s, 720, 650)
	if err := tt.Click("Paper"); err != nil {
		t.Fatal(err)
	}
	if got := w.State().Appearance; got.Auto != "off" || got.Theme != "paper" {
		t.Fatalf("selecting the displayed card must stop automation: %+v", got)
	}
}

func TestSettingsThemeCardsAcrossLocales(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			w, err := openWorkspace(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w.localePreference = locale
			w.appearance.Auto = "off"
			s := &settingsWindow{desktop: &Desktop{w: w}}
			tt := newSettingsTester(t, s, 640, 920)
			for _, theme := range themes {
				name := s.text(themeTextKeys[theme.ID][0])
				r, ok := tt.Find(name)
				if !ok || r.X < 24 || r.X+r.W > 616 || r.Y < 0 || r.Y+r.H > 870 {
					t.Fatalf("theme %s does not fit the small window: %+v", name, r)
				}
				if err := tt.Click(name); err != nil {
					t.Fatal(err)
				}
				if got := w.State().Appearance; got.Theme != theme.ID || got.Auto != "off" {
					t.Fatalf("theme card %s did not save: %+v", theme.ID, got)
				}
			}
		})
	}
}

// As in the page's dialog, Studio runs four across and the check of a
// Seasons or Studio card sits on its tag row, clear of the name, which can
// run to the card's right edge (Catppuccin Latte).
func TestSettingsCheckStaysClearOfThemeNames(t *testing.T) {
	near := func(c color.RGBA, k s.Color) bool {
		d := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
		return d(c.R, k.R)+d(c.G, k.G)+d(c.B, k.B) < 30
	}
	render := func(locale, selected string, width float32) (*ui.Tester, *settingsWindow) {
		w, err := openWorkspace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w.localePreference = locale
		w.appearance.Theme, w.appearance.Auto = selected, "off"
		s := &settingsWindow{desktop: &Desktop{w: w}}
		return newSettingsTester(t, s, width, 1000), s
	}
	for _, locale := range []string{"en", "zh-Hans"} {
		for _, width := range []float32{720, 640} {
			plain, _ := render(locale, "paper", width)
			for _, theme := range themes {
				if theme.Series == "hours" {
					continue
				}
				tt, s := render(locale, theme.ID, width)
				r, ok := tt.Find(s.text(themeTextKeys[theme.ID][0]))
				if !ok {
					t.Fatalf("%s: no card", theme.ID)
				}
				if theme.ID == "github" && width == 720 {
					across := 0
					for _, other := range themes {
						if o, _ := tt.Find(s.text(themeTextKeys[other.ID][0])); other.Series == "studio" && o.Y == r.Y {
							across++
						}
					}
					if across != 4 {
						t.Errorf("%s: %d Studio cards across, want 4", locale, across)
					}
				}
				// The check is the accent the unselected card lacks, the text
				// what it showed too. The border's rounded corners are left out.
				img, before, nt := tt.Image(), plain.Image(), nativeThemes[theme.ID]
				x0, y0, x1, y1 := int(r.X)+8, int(r.Y)+6, int(r.X+r.W)-6, int(r.Y+r.H)-6
				inside := func(x, y int) bool {
					return x >= x0 && x < x1 && y >= y0 && y < y1 && !((x < x0+6 || x >= x1-6) && (y < y0+6 || y >= y1-6))
				}
				had := func(x, y int, match func(color.RGBA) bool) bool { return match(before.RGBAAt(x, y)) }
				accent := func(c color.RGBA) bool { return near(c, nt.Accent) }
				ink := func(c color.RGBA) bool { return !near(c, nt.Surface) }
				check := image.Rectangle{Min: image.Pt(1<<20, 1<<20)}
				var text []image.Point
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if !inside(x, y) {
							continue
						}
						if c := img.RGBAAt(x, y); accent(c) && !had(x, y, accent) {
							check = check.Union(image.Rect(x, y, x+1, y+1))
						} else if ink(c) && had(x, y, ink) {
							text = append(text, image.Pt(x, y))
						}
					}
				}
				where := fmt.Sprintf("%s %s %gpx", locale, theme.ID, width)
				if check.Dx() == 0 || check.Dx() > 16 || check.Dy() > 16 {
					t.Fatalf("%s: check not found alone: %v in %+v", where, check, r)
				}
				if float32(check.Min.Y) < r.Y+r.H/2 {
					t.Errorf("%s: check at %v is not on the tag row of %+v", where, check, r)
				}
				clear := check.Inset(-2)
				for _, p := range text {
					if p.In(clear) {
						t.Errorf("%s: text at %v touches the check at %v", where, p, check)
						break
					}
				}
			}
		}
	}
}

// The selected card's second border pixel is drawn inside the first, as the
// page's inset shadow is, so the card's name stays where it was.
func TestSettingsSelectedCardKeepsItsContentInPlace(t *testing.T) {
	render := func(selected string) *ui.Tester {
		w, err := openWorkspace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w.localePreference = "en"
		w.appearance.Theme, w.appearance.Auto = selected, "off"
		return newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, 720, 1000)
	}
	plain := render("paper")
	for _, theme := range themes {
		if theme.Series == "hours" {
			continue // centred, so a thicker border never moved it
		}
		tt, nt := render(theme.ID), nativeThemes[theme.ID]
		r, ok := tt.Find(locales.Catalog.Format("en", themeTextKeys[theme.ID][0], nil))
		if !ok {
			t.Fatalf("%s: no card", theme.ID)
		}
		// The top half, clear of the stripe, the border and its corners.
		name := func(img *image.RGBA) image.Rectangle {
			box := image.Rectangle{}
			for y := int(r.Y) + 4; y < int(r.Y+r.H/2); y++ {
				for x := int(r.X) + 10; x < int(r.X+r.W)-10; x++ {
					c := img.RGBAAt(x, y)
					if d := colourDistance(s.RGB(c.R, c.G, c.B), nt.Surface); d > 10 {
						box = box.Union(image.Rect(x, y, x+1, y+1))
					}
				}
			}
			return box
		}
		if before, after := name(plain.Image()), name(tt.Image()); before.Empty() || before != after {
			t.Errorf("%s: name drawn at %v when selected, %v when not", theme.ID, after, before)
		}
	}
}

// The chosen segment of Switch Automatically is Background on a muted track,
// which nord, catppuccin, gruvbox and rosepine make one colour, so an accent
// ring marks it, as on the page. The ring may fall across two pixels.
func TestSettingsChosenSegmentShowsInEveryTheme(t *testing.T) {
	for _, theme := range themes {
		w, err := openWorkspace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w.localePreference = "en"
		w.appearance.Theme, w.appearance.Auto = theme.ID, "off"
		tt := newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, 720, 1080)
		r, ok := tt.Find("Off")
		if !ok || !onScreen(r, 720, 1080) {
			t.Fatalf("%s: segment Off not on screen: %+v", theme.ID, r)
		}
		img, nt := tt.Image(), nativeThemes[theme.ID]
		ringed := func(x, y, dx, dy int) bool {
			for i := -1; i <= 1; i++ {
				c := img.RGBAAt(x+i*dx, y+i*dy)
				pixel := s.RGB(c.R, c.G, c.B)
				if ring := colourDistance(pixel, nt.Accent); ring < colourDistance(pixel, nt.Background) && ring < colourDistance(pixel, nt.muted) {
					return true
				}
			}
			return false
		}
		x0, y0, x1, y1 := int(r.X+0.5), int(r.Y+0.5), int(r.X+r.W-0.5), int(r.Y+r.H-0.5)
		missing := 0
		for x := x0 + 6; x < x1-6; x++ {
			if !ringed(x, y0, 0, 1) || !ringed(x, y1, 0, 1) {
				missing++
			}
		}
		for y := y0 + 6; y < y1-6; y++ {
			if !ringed(x0, y, 1, 0) || !ringed(x1, y, 1, 0) {
				missing++
			}
		}
		if missing > 0 {
			t.Errorf("%s: %d edge points of the chosen segment %+v show no accent ring", theme.ID, missing, r)
		}
	}
}

// A button's hover and press show on its face in every theme; solare's card
// and muted are one colour.
func TestSettingsButtonHoverShowsInEveryTheme(t *testing.T) {
	for _, theme := range themes {
		w, err := openWorkspace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w.localePreference = "en"
		w.appearance.Theme, w.appearance.Auto = theme.ID, "off"
		sw := &settingsWindow{desktop: &Desktop{w: w}}
		sw.open("capture")
		tt := newSettingsTester(t, sw, 640, 560)
		// The label is centred in a wider button: its face shows left of it.
		r, ok := tt.Find(displaySettingsShortcut(w.State().Capture.Shortcut))
		if !ok {
			t.Fatalf("%s: shortcut button not found: %q", theme.ID, tt.Texts())
		}
		face := func() s.Color {
			c := tt.Image().RGBAAt(int(r.X)-8, int(r.Y+r.H/2))
			return s.RGB(c.R, c.G, c.B)
		}
		rest := face()
		center := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
		tt.MoveTo(center)
		hover := face()
		tt.Press(center, 0)
		pressed := face()
		tt.Release(center)
		for _, pair := range []struct {
			name string
			a, b s.Color
		}{{"hover", hover, rest}, {"press", pressed, rest}, {"press after hover", pressed, hover}} {
			if d := colourDistance(pair.a, pair.b); d < 4 {
				t.Errorf("%s: %s changes the button's face by %.1f", theme.ID, pair.name, d)
			}
		}
	}
}

func TestSettingsSystemThemeDoesNotFollowSelectedCardDarkness(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Theme, w.appearance.Auto = "moon", "off"
	sw := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, sw, 720, 1080)
	if sw.shownTheme().Background != nativeThemes["moon"].Background {
		t.Fatal("settings did not adopt the document's palette")
	}
	if err := tt.Click("Follow System"); err != nil {
		t.Fatal(err)
	}
	if sw.shownTheme().Background != nativeThemes["paper"].Background {
		t.Fatal("a selected dark theme changed the system's light appearance")
	}
	tt.SetDark(true)
	if sw.shownTheme().Background != nativeThemes["ink"].Background {
		t.Fatal("settings did not follow the system's dark appearance")
	}
	tt.Key(0, ui.KeyHome)
	if got := w.State().Appearance; got.Auto != "off" || got.Theme != "ink" {
		t.Fatalf("keyboard automation controls changed the displayed theme: %+v", got)
	}
}

// revealControl scrolls the window a little at a time until the element
// labeled label is on screen, then clicks it and checks that it opened its
// menu. It scrolls to the control rather than a fixed distance because the
// heights of the texts come from the desktop's fonts: the same fixed
// distance can reach the bottom with one platform's text metrics and stop
// short with another's. The Tester's Find walks labels without checking
// geometry, so a control clipped out of view has an empty box whose center
// Click can still take for a click on the control.
func revealControl(t *testing.T, tt *ui.Tester, width, height float32, label, option string) {
	t.Helper()
	const step, tries = 80, 30
	seen := false
	for i := 0; i < tries; i++ {
		if r, ok := tt.Find(label); ok && onScreen(r, width, height) {
			seen = true
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %q: %v", label, err)
			}
			if _, ok := tt.Find(option); ok {
				return
			}
		}
		tt.Scroll(ui.Point{X: width / 2, Y: height / 2}, 0, step)
	}
	if seen {
		t.Fatalf("clicking %q did not open its menu: %q", label, tt.Texts())
	}
	t.Fatalf("settings did not scroll %q into view: %q", label, tt.Texts())
}

// onScreen reports whether r is a box with an area that lies wholly inside a
// window of the given size.
func onScreen(r ui.Rect, width, height float32) bool {
	return r.W > 0 && r.H > 0 && r.X >= 0 && r.Y >= 0 &&
		r.X+r.W <= width && r.Y+r.H <= height
}

func TestSettingsSmallWindowCanScrollToTypography(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Layout, w.appearance.Source = "split", true
	s := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, s, 640, 500)
	// The typography row starts below the fold: the settings window at its
	// minimum size exists to prove the user can scroll to it.
	if r, ok := tt.Find("Body Font Size"); ok && onScreen(r, 640, 500) {
		t.Fatalf("typography is visible at 640x500 before scrolling: %+v", r)
	}
	revealControl(t, tt, 640, 500, "Body Font Size", "15")
	if !tt.Focused("18") {
		t.Fatalf("typography menu did not take the focus: %q", tt.Texts())
	}
	for _, size := range []string{"15", "16", "17", "18", "19", "20", "21", "22"} {
		if _, ok := tt.Find(size); !ok {
			t.Fatalf("font size menu does not offer %q: %q", size, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if !tt.Focused("Body Font Size") {
		t.Fatalf("typography select did not take back the focus: %q", tt.Texts())
	}
	got := w.State().Appearance
	if got.FontSize != 22 || got.Layout != "split" || !got.Source {
		t.Fatalf("scrolled typography control did not preserve editor preferences: %+v", got)
	}
}

// systemThemeWorkspace follows the system's appearance, so the appearance
// tab shows the selects of the light and the dark theme.
func systemThemeWorkspace(t *testing.T) *Workspace {
	t.Helper()
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Auto = "system"
	return w
}

// settingsMenu reads the open menu of a settings select: the box of its
// panel and its options, in order.
func settingsMenu(tt *ui.Tester) (panel ui.Rect, items []ui.AccessInfo) {
	for _, a := range tt.AccessAll() {
		switch a.Role {
		case ui.RoleMenu:
			panel = a.Bounds
		case ui.RoleMenuItemRadio:
			items = append(items, a)
		}
	}
	return panel, items
}

// openSettingsMenu scrolls the settings until the select labeled label is
// on screen, clicks it and returns its open menu.
func openSettingsMenu(t *testing.T, tt *ui.Tester, width, height float32, label string) (ui.Rect, []ui.AccessInfo) {
	t.Helper()
	for i := 0; i < 60; i++ {
		if b, ok := tt.AccessByRole(ui.RolePopUpButton, label); ok && onScreen(b.Bounds, width, height) {
			tt.ClickAt(ui.Point{X: b.Bounds.X + b.Bounds.W/2, Y: b.Bounds.Y + b.Bounds.H/2})
			panel, items := settingsMenu(tt)
			if panel.H <= 0 || len(items) == 0 {
				t.Fatalf("clicking %q did not open its menu: %q", label, tt.Texts())
			}
			return panel, items
		}
		tt.Scroll(ui.Point{X: width / 2, Y: height / 2}, 0, 60)
	}
	t.Fatalf("settings did not scroll %q into view: %q", label, tt.Texts())
	return ui.Rect{}, nil
}

// inPanel reports whether r lies within panel, give or take half a pixel.
func inPanel(r, panel ui.Rect) bool {
	return r.X >= panel.X-0.5 && r.Y >= panel.Y-0.5 &&
		r.X+r.W <= panel.X+panel.W+0.5 && r.Y+r.H <= panel.Y+panel.H+0.5
}

func near(a, b float32) bool { return a-b < 0.5 && b-a < 0.5 }

// Since MyGo 0.10 an open select's panel is no taller than the window has
// room for, and the 13 dark themes need more than that in the smallest
// settings window, more so with larger text. No option may spill out of
// the panel, and End brings the last one into it to be chosen.
func TestSettingsLongMenuScrollsInsideItsPanel(t *testing.T) {
	for _, scale := range []float32{1, 1.5, 2} {
		w := systemThemeWorkspace(t)
		tt := newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, 640, 500)
		tt.SetPreferences(ui.Preferences{TextScale: scale})
		panel, items := openSettingsMenu(t, tt, 640, 500, "Dark")
		if len(items) != 13 {
			t.Fatalf("x%v: the dark theme menu offers %d themes, want 13", scale, len(items))
		}
		for _, item := range items {
			if item.Bounds.W > 0 && item.Bounds.H > 0 && !inPanel(item.Bounds, panel) {
				t.Fatalf("x%v: %q spills out of its menu: %+v, panel %+v", scale, item.Name, item.Bounds, panel)
			}
		}
		full := items[0].Bounds.H
		if items[0].Name != "Lamplight" || full <= 0 {
			t.Fatalf("x%v: the menu does not open at its first theme: %q %+v", scale, items[0].Name, items[0].Bounds)
		}
		tt.Key(0, ui.KeyEnd)
		panel, items = settingsMenu(tt)
		if last := items[len(items)-1]; last.Name != "GitHub Dark" || !near(last.Bounds.H, full) || !inPanel(last.Bounds, panel) {
			t.Fatalf("x%v: End did not bring the last theme into the menu: %q %+v, panel %+v", scale, last.Name, last.Bounds, panel)
		}
		tt.Key(0, ui.KeyEnter)
		if got := w.State().Appearance.DarkTheme; got != "ghdark" {
			t.Fatalf("x%v: choosing the last theme set the dark theme to %q, want ghdark", scale, got)
		}
	}
}

// The wheel over an open menu scrolls the menu, not the settings behind
// it, and the theme it brings into view takes a click.
func TestSettingsLongMenuScrollsWithTheWheel(t *testing.T) {
	w := systemThemeWorkspace(t)
	tt := newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, 640, 500)
	tt.SetPreferences(ui.Preferences{TextScale: 1.5})
	panel, items := openSettingsMenu(t, tt, 640, 500, "Dark")
	full := items[0].Bounds.H
	before, _ := tt.AccessByRole(ui.RolePopUpButton, "Dark")
	tt.Scroll(ui.Point{X: panel.X + panel.W/2, Y: panel.Y + panel.H/2}, 0, 600)
	panel, items = settingsMenu(tt)
	last := items[len(items)-1]
	if last.Name != "GitHub Dark" || !near(last.Bounds.H, full) || !inPanel(last.Bounds, panel) {
		t.Fatalf("the wheel did not bring the last theme into the menu: %q %+v, panel %+v", last.Name, last.Bounds, panel)
	}
	if after, _ := tt.AccessByRole(ui.RolePopUpButton, "Dark"); after.Bounds.Y != before.Bounds.Y {
		t.Fatalf("the wheel scrolled the settings behind the menu: the select moved from y=%v to y=%v", before.Bounds.Y, after.Bounds.Y)
	}
	tt.ClickAt(ui.Point{X: last.Bounds.X + last.Bounds.W/2, Y: last.Bounds.Y + last.Bounds.H/2})
	if got := w.State().Appearance.DarkTheme; got != "ghdark" {
		t.Fatalf("clicking the scrolled-to theme set the dark theme to %q, want ghdark", got)
	}
}

// A list that fits keeps its look: every option whole and as wide as the
// menu (inside its padding of 4 and border of 1), nothing to scroll.
func TestSettingsShortMenusKeepTheirLook(t *testing.T) {
	w := systemThemeWorkspace(t)
	tt := newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, 720, 760)
	panel, items := openSettingsMenu(t, tt, 720, 760, "Body Font Size")
	if len(items) != 8 {
		t.Fatalf("the font size menu offers %d sizes, want 8", len(items))
	}
	for _, item := range items {
		if item.Bounds.H <= 0 || !near(item.Bounds.H, items[0].Bounds.H) || !inPanel(item.Bounds, panel) || item.Bounds.W < panel.W-10.5 {
			t.Fatalf("font size %q does not show whole across its menu: %+v, panel %+v", item.Name, item.Bounds, panel)
		}
	}
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if got := w.State().Appearance.FontSize; got != 22 {
		t.Fatalf("choosing the last size set the font size to %d, want 22", got)
	}
}

// Screen readers find a menu's options right in the menu, as in MyGo's own
// Select and as before long menus scrolled: the scroll that holds them is
// no stop of its own, in a short menu or a long one.
func TestSettingsMenusOfferTheirOptionsDirectly(t *testing.T) {
	for _, menu := range []struct {
		label         string
		width, height float32
	}{{"Body Font Size", 720, 760}, {"Dark", 640, 500}} {
		w := systemThemeWorkspace(t)
		tt := newSettingsTester(t, &settingsWindow{desktop: &Desktop{w: w}}, menu.width, menu.height)
		panel, _ := openSettingsMenu(t, tt, menu.width, menu.height, menu.label)
		for _, a := range tt.AccessAll() {
			if a.Role == ui.RoleScroll && a.Bounds.H > 0 && inPanel(a.Bounds, panel) {
				t.Errorf("%q: screen readers meet a scroll area inside the menu before its options: %+v, panel %+v", menu.label, a.Bounds, panel)
				break
			}
		}
	}
}

func TestSettingsRespectDesktopAccessibilityPreferences(t *testing.T) {
	w, err := openWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.localePreference = "en"
	w.appearance.Auto = "off"
	sw := &settingsWindow{desktop: &Desktop{w: w}}
	tt := newSettingsTester(t, sw, 720, 860)
	before := sw.shownTheme()
	card, _ := tt.Find("Dawn")
	tt.SetPreferences(ui.Preferences{TextScale: 1.5, HighContrast: true})
	displayed := sw.shownTheme()
	if displayed.FontSize != before.FontSize*1.5 || displayed.Border == before.Border || displayed.TextMuted == before.TextMuted {
		t.Fatalf("custom settings discarded desktop accessibility preferences: before=%+v, after=%+v", before, displayed)
	}
	scaled, _ := tt.Find("Dawn")
	if scaled.H < card.H*1.5 || scaled.X+scaled.W > 696 {
		t.Fatalf("theme preview did not make room for larger text: %+v", scaled)
	}
	if err := tt.Click("Quick Note"); err != nil {
		t.Fatal(err)
	}
	displayed = sw.shownTheme()
	if displayed.FontSize != before.FontSize*1.5 || displayed.TextMuted == before.TextMuted {
		t.Fatal("accessibility preferences were lost on another settings tab")
	}
	if err := tt.Click("Appearance"); err != nil {
		t.Fatal(err)
	}
	tt.Scroll(ui.Point{X: 600, Y: 600}, 0, 1800)
	if err := tt.Click("Body Font Size"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if w.State().Appearance.FontSize != 22 {
		t.Fatal("large-text layout hid the typography controls")
	}
}

func TestNativeDisplayedThemeMatchesAutomaticModes(t *testing.T) {
	for _, tc := range []struct {
		auto, date string
		dark       bool
		want       string
	}{
		{"off", "2026-10-28T19:00:00", false, "lotus"},
		{"system", "2026-10-28T19:00:00", false, "warm"},
		{"system", "2026-10-28T19:00:00", true, "moon"},
		{"hours", "2026-10-28T19:00:00", false, "lamp"},
		{"seasons", "2026-01-01T00:00:00", false, "moonwhite"},
		{"seasons", "2026-02-03T23:59:59", false, "moonwhite"},
		{"seasons", "2026-02-04T00:00:00", false, "mist"},
		{"seasons", "2026-05-05T00:00:00", false, "lotus"},
		{"seasons", "2026-08-07T00:00:00", false, "autumn"},
		{"seasons", "2026-11-07T00:00:00", false, "moonwhite"},
		{"seasons", "2026-08-07T00:00:00", true, "indigo"},
	} {
		now, err := time.Parse("2006-01-02T15:04:05", tc.date)
		if err != nil {
			t.Fatal(err)
		}
		p := Appearance{Theme: "lotus", Auto: tc.auto, LightTheme: "warm", DarkTheme: "moon"}
		if got := resolveAppearanceTheme(p, now, tc.dark); got != tc.want {
			t.Errorf("%s at %s (dark %v): %s, want %s", tc.auto, tc.date, tc.dark, got, tc.want)
		}
	}
}

// agentTestSettings is the settings window, in English, of a Liubai that
// installs for agents into a home folder of the test's own, which holds the
// folders named, such as ".claude", and for the program exe.
func agentTestSettings(t *testing.T, exe string, folders ...string) (*settingsWindow, string) {
	t.Helper()
	home := t.TempDir()
	for _, f := range folders {
		if err := os.MkdirAll(filepath.Join(home, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &settingsWindow{desktop: &Desktop{w: agentTestWorkspace(t), agentHome: home, agentExe: exe}}, home
}

// agentTestCount is how many of texts are s.
func agentTestCount(texts []string, s string) int {
	n := 0
	for _, text := range texts {
		if text == s {
			n++
		}
	}
	return n
}

// agentTestTab shows the settings window s, at the Agent tab, in a window
// of the size it opens at.
func agentTestTab(t *testing.T, s *settingsWindow) *ui.Tester {
	t.Helper()
	return agentTestTabIn(t, s, 720, 760)
}

// agentTestTabIn shows the settings window s, at the Agent tab, in a window
// of width by height.
func agentTestTabIn(t *testing.T, s *settingsWindow, width, height float32) *ui.Tester {
	t.Helper()
	tt := newSettingsTester(t, s, width, height)
	if err := tt.Click("Agent"); err != nil {
		t.Fatal(err)
	}
	return tt
}

// agentTestLongLog has Codex create n drafts, "Note 1" to "Note n": a log
// that the smallest settings window (640×500) shows only the top of.
func agentTestLongLog(t *testing.T, w *Workspace, n int) []AgentResult {
	t.Helper()
	var changes []AgentResult
	for i := 1; i <= n; i++ {
		args := AgentArgs{Title: fmt.Sprintf("Note %d", i), Content: "Text\n"}
		changes = append(changes, agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: args}))
	}
	return changes
}

// agentTestInView is the box of the text s in the smallest settings window,
// and fails the test unless the text is in view there: the box of a text
// that the window's scrolling hides is empty.
func agentTestInView(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok || !onScreen(r, 640, 500) {
		t.Fatalf("%q is not in view: %+v (found %v); texts %q", s, r, ok, tt.Texts())
	}
	return r
}

// agentTestTextWith is the first text the window shows that has part in it.
func agentTestTextWith(t *testing.T, tt *ui.Tester, part string) string {
	t.Helper()
	for _, text := range tt.Texts() {
		if strings.Contains(text, part) {
			return text
		}
	}
	t.Fatalf("no text has %q: %q", part, tt.Texts())
	return ""
}

// agentTestBetween fails the test unless the box r, of what, lies below the
// box above and over the box below.
func agentTestBetween(t *testing.T, what string, r, above, below ui.Rect) {
	t.Helper()
	if r.Y < above.Y+above.H || r.Y+r.H > below.Y {
		t.Errorf("%s at %+v is not between %+v and %+v", what, r, above, below)
	}
}

func TestSettingsAgentTabInstallsAndRemoves(t *testing.T) {
	s, home := agentTestSettings(t, agentTestApp, ".claude")
	w := s.desktop.w
	tt := agentTestTab(t, s)
	if !tt.HasText("Let agents use Liubai") || !tt.HasText("Install for Agents") {
		t.Fatalf("the Agent tab offers no install: %q", tt.Texts())
	}
	if err := tt.Click("Install for Agents"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Installed: Claude Code") || !w.AgentEnabled() {
		t.Fatalf("after installing: %q, agents let in: %v", tt.Texts(), w.AgentEnabled())
	}
	launcher, claude, _ := agentTestPlaces(agentInstaller{Home: home})
	agentTestRead(t, launcher)
	agentTestRead(t, filepath.Join(claude, "SKILL.md"))
	if err := tt.Click("Remove"); err != nil {
		t.Fatal(err)
	}
	agentTestGone(t, launcher)
	agentTestGone(t, claude)
	if w.AgentEnabled() || !tt.HasText("Install for Agents") || tt.HasText("Installed: Claude Code") {
		t.Fatalf("after removing: %q, agents let in: %v", tt.Texts(), w.AgentEnabled())
	}
}

// macOS runs an app opened where it was downloaded from a temporary copy,
// which is gone once it quits: nothing is installed for it, and the user is
// told to move Liubai first, under the button, however long the log is.
func TestSettingsAgentRefusesTranslocatedApp(t *testing.T) {
	s, home := agentTestSettings(t, agentTestTranslocated, ".claude")
	agentTestLongLog(t, s.desktop.w, 15)
	tt := agentTestTabIn(t, s, 640, 500)
	if err := tt.Click("Install for Agents"); err != nil {
		t.Fatal(err)
	}
	refusal := agentTestInView(t, tt, "Move Liubai to the Applications folder first, then install it for agents.")
	button, log := agentTestInView(t, tt, "Install for Agents"), agentTestInView(t, tt, "Changes by agents (kept for 30 days)")
	agentTestBetween(t, "the refusal", refusal, button, log)
	if s.desktop.w.AgentEnabled() {
		t.Fatalf("agents were let in: %q", tt.Texts())
	}
	if got := agentTestTree(t, home); !reflect.DeepEqual(got, map[string]string{".": "/", ".claude": "/"}) {
		t.Errorf("the home folder became %q", got)
	}
}

func TestSettingsAgentShowsWhatWasInstalled(t *testing.T) {
	for _, tc := range []struct{ locale, want string }{
		{"en", "Installed: Claude Code, Codex"},
		{"zh-Hans", "已安装：Claude Code、Codex"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			s, home := agentTestSettings(t, agentTestApp)
			// Liubai's skills for both agents, as Install leaves them.
			for _, skills := range []string{filepath.Join(".claude", "skills"), filepath.Join(".agents", "skills")} {
				agentTestWrite(t, filepath.Join(home, skills, "liubai", ".liubai-managed"), "0.8.0")
			}
			s.desktop.w.localePreference = tc.locale
			if err := s.desktop.w.SetAgentEnabled(true); err != nil {
				t.Fatal(err)
			}
			if tt := agentTestTab(t, s); !tt.HasText(tc.want) {
				t.Fatalf("want %q: %q", tc.want, tt.Texts())
			}
		})
	}
	t.Run("no agent", func(t *testing.T) {
		s, home := agentTestSettings(t, agentTestApp)
		tt := agentTestTab(t, s)
		if err := tt.Click("Install for Agents"); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText("The liubai command is installed, but Claude Code and Codex were not found.") || tt.HasText("Installed:") {
			t.Fatalf("installed for no agent: %q", tt.Texts())
		}
		// Installing again, once Claude Code is there, shows it installed.
		if err := tt.Click("Remove"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("Install for Agents"); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText("Installed: Claude Code") || tt.HasText("were not found") {
			t.Fatalf("installed again with Claude Code there: %q", tt.Texts())
		}
	})
	t.Run("command taken", func(t *testing.T) {
		s, home := agentTestSettings(t, agentTestApp, ".claude")
		launcher, _, _ := agentTestPlaces(agentInstaller{Home: home})
		agentTestWrite(t, launcher, "#!/bin/sh\nexec /opt/other/liubai \"$@\"\n")
		tt := agentTestTab(t, s)
		if err := tt.Click("Install for Agents"); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText(launcher+" belongs to another program, so the skill uses Liubai’s full path instead.") || !tt.HasText("Installed: Claude Code") {
			t.Fatalf("the launcher's place is taken: %q", tt.Texts())
		}
	})
	t.Run("connection", func(t *testing.T) {
		s, _ := agentTestSettings(t, agentTestApp)
		if err := s.desktop.w.SetAgentEnabled(true); err != nil {
			t.Fatal(err)
		}
		s.desktop.agentErr = errors.New("another Liubai is listening")
		if tt := agentTestTab(t, s); !tt.HasText("Couldn’t open the connection for agents: another Liubai is listening") {
			t.Fatalf("the socket's failure is not shown: %q", tt.Texts())
		}
	})
}

func TestSettingsAgentLogListsAndUndoes(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestApp)
	w := s.desktop.w
	inbox := agentTestApply(t, w, AgentApplyRequest{Command: "new", Args: AgentArgs{Title: "Inbox", Content: "# Inbox\n"}})
	notes := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "Meeting notes", Content: "# Agenda\n"}})
	tt := agentTestTab(t, s)
	clock := w.AgentChanges()[0].Time.Format("15:04")
	if !tt.HasText("Created “Meeting notes”") || !tt.HasText("Codex") || !tt.HasText("Created “Inbox”") || !tt.HasText(clock) {
		t.Fatalf("the log does not list the changes: %q", tt.Texts())
	}
	// An agent with no name is "Agent", as on the tab.
	if n := agentTestCount(tt.Texts(), "Agent"); n != 2 {
		t.Errorf("%d texts say Agent, want the tab and the change: %q", n, tt.Texts())
	}
	// The newest change comes first.
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Undone") {
		t.Fatalf("the change is not shown undone: %q", tt.Texts())
	}
	w.mu.Lock()
	_, there := w.docs[notes.Reply.ID]
	w.mu.Unlock()
	if there {
		t.Error("the document the agent created is still there")
	}
	agentTestGet(t, w, inbox.Reply.ID)
	if n := agentTestCount(tt.Texts(), "Undo"); n != 1 {
		t.Errorf("%d changes offer Undo, want the one not undone: %q", n, tt.Texts())
	}
}

// An undo that leaves a document as it is says so in the row of the change,
// in view where the user clicked, however long the log is.
func TestSettingsAgentUndoSaysWhatItKept(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestApp)
	w := s.desktop.w
	changes := agentTestLongLog(t, w, 15)
	d := agentTestGet(t, w, changes[14].Reply.ID) // Note 15, listed first
	if _, err := w.Update(Edit{ID: d.ID, Revision: d.Revision, Content: d.Content + "My conclusion\n"}); err != nil {
		t.Fatal(err)
	}
	tt := agentTestTabIn(t, s, 640, 500)
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	kept := agentTestInView(t, tt, "“Note 15” changed afterwards, so it was kept.")
	agentTestBetween(t, "the note", kept, agentTestInView(t, tt, "Created “Note 15”"), agentTestInView(t, tt, "Created “Note 14”"))
	if agentTestCount(tt.Texts(), "Undone") != 1 {
		t.Errorf("want Note 15 undone: %q", tt.Texts())
	}
	agentTestGet(t, w, d.ID)
}

// An undo that fails says why in the row of the change, in view where the
// user clicked, however long the log is, and the change can be undone later.
func TestSettingsAgentShowsWhyUndoFailed(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestApp)
	w := s.desktop.w
	changes := agentTestLongLog(t, w, 15)
	// A file where the trash goes keeps the draft out of it.
	trash := filepath.Join(w.root, "trash")
	if err := os.RemoveAll(trash); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trash, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tt := agentTestTabIn(t, s, 640, 500)
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	failure := agentTestInView(t, tt, agentTestTextWith(t, tt, trash))
	agentTestBetween(t, "the failure", failure, agentTestInView(t, tt, "Created “Note 15”"), agentTestInView(t, tt, "Created “Note 14”"))
	if agentTestCount(tt.Texts(), "Undo") != 15 || tt.HasText("Undone") {
		t.Errorf("the change cannot be undone again: %q", tt.Texts())
	}
	agentTestGet(t, w, changes[14].Reply.ID)
}

// A Remove that turns agents away but cannot delete what was installed says
// so under the button, which offers to install again, however long the log
// is.
func TestSettingsAgentRemoveErrorShowsUnderItsButton(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder's permissions do not keep Windows from deleting the files in it")
	}
	if os.Geteuid() == 0 {
		t.Skip("permissions do not stop root")
	}
	s, home := agentTestSettings(t, agentTestApp, ".claude")
	agentTestLongLog(t, s.desktop.w, 15)
	tt := agentTestTabIn(t, s, 640, 500)
	if err := tt.Click("Install for Agents"); err != nil {
		t.Fatal(err)
	}
	// The launcher's folder keeps the launcher from being deleted.
	launcher, _, _ := agentTestPlaces(agentInstaller{Home: home})
	bin := filepath.Dir(launcher)
	if err := os.Chmod(bin, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bin, 0o755) })
	if err := tt.Click("Remove"); err != nil {
		t.Fatal(err)
	}
	if s.desktop.w.AgentEnabled() {
		t.Error("agents are still let in")
	}
	failure := agentTestInView(t, tt, agentTestTextWith(t, tt, launcher))
	button, log := agentTestInView(t, tt, "Install for Agents"), agentTestInView(t, tt, "Changes by agents (kept for 30 days)")
	agentTestBetween(t, "the failure", failure, button, log)
	agentTestRead(t, launcher)
}

// An Undo clicked while the page still undoes another change is refused, in
// its own row, and the other change's result, when it comes, leaves that
// refusal where it is; the row's next Undo clears it.
func TestSettingsAgentBusyUndoKeepsItsRow(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestApp)
	w := s.desktop.w
	first := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "Meeting notes", Content: "# Agenda\n"}})
	second := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "Inbox", Content: "Text\n"}})
	tt := agentTestTabIn(t, s, 640, 500)
	// The page refuses the second at once, and answers the first once it is
	// done with it.
	busy := locales.In("en").FCaptureBusy()
	s.agentUndone(second.Reply.Change, AgentResult{Error: &AgentFailure{Code: "busy", Message: busy}})
	s.agentUndone(first.Reply.Change, s.desktop.UndoAgentChange(first.Reply.Change))
	tt.Frame()
	refusal := agentTestInView(t, tt, busy)
	agentTestBetween(t, "the refusal", refusal, agentTestInView(t, tt, "Created “Inbox”"), agentTestInView(t, tt, "Created “Meeting notes”"))
	if agentTestCount(tt.Texts(), "Undo") != 1 || agentTestCount(tt.Texts(), "Undone") != 1 {
		t.Errorf("want Inbox to offer Undo and Meeting notes undone: %q", tt.Texts())
	}
	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText(busy) || agentTestCount(tt.Texts(), "Undone") != 2 {
		t.Errorf("want both undone, and the refusal gone: %q", tt.Texts())
	}
}

// What the Agent tab said of the clicks before, under the button and in the
// rows of the log, is gone when the settings window is shown again.
func TestSettingsAgentShownAgainForgetsWhatItSaid(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestTranslocated)
	w := s.desktop.w
	first := agentTestApply(t, w, AgentApplyRequest{Agent: "Codex", Command: "new", Args: AgentArgs{Title: "Meeting notes", Content: "# Agenda\n"}})
	tt := agentTestTabIn(t, s, 640, 500)
	if err := tt.Click("Install for Agents"); err != nil {
		t.Fatal(err)
	}
	busy := locales.In("en").FCaptureBusy()
	s.agentUndone(first.Reply.Change, AgentResult{Error: &AgentFailure{Code: "busy", Message: busy}})
	tt.Frame()
	refusal := "Move Liubai to the Applications folder first, then install it for agents."
	if !tt.HasText(refusal) || !tt.HasText(busy) {
		t.Fatalf("want the refusal and the busy undo shown: %q", tt.Texts())
	}
	s.open("agent")
	tt.Frame()
	if tt.HasText(refusal) || tt.HasText(busy) {
		t.Errorf("the window shown again says what it said before: %q", tt.Texts())
	}
}

func TestSettingsAgentLogEmpty(t *testing.T) {
	s, _ := agentTestSettings(t, agentTestApp)
	tt := agentTestTab(t, s)
	if !tt.HasText("Changes by agents (kept for 30 days)") || !tt.HasText("Agents haven’t changed any documents yet.") {
		t.Fatalf("the empty log is not shown: %q", tt.Texts())
	}
}

func TestSettingsFourTabsFitSmallestWindow(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			s, _ := agentTestSettings(t, agentTestApp)
			s.desktop.w.localePreference = locale
			tt := newSettingsTester(t, s, 640, 500)
			for tab, key := range []string{"fAppearance", "fQuickNote", "fLanguage", "fAgent"} {
				title := s.text(key)
				if r, ok := tt.Find(title); !ok || !onScreen(r, 640, 500) || r.X < 24 || r.X+r.W > 616 {
					t.Fatalf("tab %q does not fit the smallest window: %+v (found %v)", title, r, ok)
				}
				if err := tt.Click(title); err != nil || s.tab.Peek() != tab {
					t.Fatalf("tab %q: %v, at tab %d", title, err, s.tab.Peek())
				}
			}
		})
	}
}

func TestAgentTimeLabel(t *testing.T) {
	en, zh := locales.In("en"), locales.In("zh-Hans")
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		at     time.Time
		en, zh string
	}{
		{time.Date(2026, 12, 6, 14, 32, 0, 0, time.Local), "Today 14:32", "今天 14:32"},
		{time.Date(2026, 12, 6, 0, 0, 0, 0, time.Local), "Today 00:00", "今天 00:00"},
		{time.Date(2026, 12, 5, 23, 59, 0, 0, time.Local), "Yesterday 23:59", "昨天 23:59"},
		{time.Date(2026, 12, 5, 9, 5, 0, 0, time.Local), "Yesterday 09:05", "昨天 09:05"},
		{time.Date(2026, 12, 4, 23, 59, 0, 0, time.Local), "Dec 4 23:59", "12月4日 23:59"},
		{time.Date(2026, 12, 1, 9, 5, 0, 0, time.Local), "Dec 1 09:05", "12月1日 09:05"},
		{time.Date(2026, 11, 7, 18, 40, 0, 0, time.Local), "Nov 7 18:40", "11月7日 18:40"},
	} {
		if got := agentTimeLabel(tc.at, now, en, "en"); got != tc.en {
			t.Errorf("%v in English: %q, want %q", tc.at, got, tc.en)
		}
		if got := agentTimeLabel(tc.at, now, zh, "zh-Hans"); got != tc.zh {
			t.Errorf("%v in Chinese: %q, want %q", tc.at, got, tc.zh)
		}
	}
	// Yesterday is the day before, across a new year too.
	if got := agentTimeLabel(time.Date(2026, 12, 31, 22, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 10, 0, 0, 0, time.Local), en, "en"); got != "Yesterday 22:00" {
		t.Errorf("the evening before New Year's Day: %q", got)
	}
	// The day and the time are those of the clock where now is.
	east := time.FixedZone("UTC+8", 8*60*60)
	if got := agentTimeLabel(time.Date(2026, 12, 5, 23, 0, 0, 0, time.UTC), time.Date(2026, 12, 6, 9, 0, 0, 0, east), en, "en"); got != "Today 07:00" {
		t.Errorf("23:00 UTC seen at 09:00 UTC+8: %q, want Today 07:00", got)
	}
}

func TestAgentActionText(t *testing.T) {
	en, zh := locales.In("en"), locales.In("zh-Hans")
	renamed := AgentChangeView{Action: "rename", Title: "Weekly", OldTitle: "Draft 3", NewTitle: "Weekly"}
	linked := func(n int) AgentChangeView { v := renamed; v.Links = n; return v }
	for _, tc := range []struct {
		v      AgentChangeView
		en, zh string
	}{
		{AgentChangeView{Action: "new", Title: "Notes"}, "Created “Notes”", "新建「Notes」"},
		{AgentChangeView{Action: "append", Title: "Notes", Count: 1}, "Appended to “Notes”", "追加到「Notes」"},
		{AgentChangeView{Action: "append", Title: "Notes", Count: 3}, "Appended to “Notes” (3 times)", "追加到「Notes」（3 次）"},
		{AgentChangeView{Action: "write", Title: "Notes"}, "Rewrote “Notes”", "改写「Notes」"},
		{AgentChangeView{Action: "tag", Title: "Notes"}, "Changed the tags of “Notes”", "改标签「Notes」"},
		{AgentChangeView{Action: "delete", Title: "Notes"}, "Deleted “Notes”", "删除「Notes」"},
		{renamed, "Renamed “Draft 3” to “Weekly”", "改标题「Draft 3」→「Weekly」"},
		{linked(1), "Renamed “Draft 3” to “Weekly” and updated links in 1 document", "改标题「Draft 3」→「Weekly」，并更新 1 篇里的链接"},
		{linked(2), "Renamed “Draft 3” to “Weekly” and updated links in 2 documents", "改标题「Draft 3」→「Weekly」，并更新 2 篇里的链接"},
	} {
		if got := agentActionText(tc.v, en); got != tc.en {
			t.Errorf("%+v in English: %q, want %q", tc.v, got, tc.en)
		}
		if got := agentActionText(tc.v, zh); got != tc.zh {
			t.Errorf("%+v in Chinese: %q, want %q", tc.v, got, tc.zh)
		}
	}
}
