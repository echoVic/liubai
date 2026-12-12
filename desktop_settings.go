package main

import (
	"runtime"
	"strconv"
	"strings"
	"time"

	"liubai/locales"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var appearanceChanged = mygo.NewEvent[AppearanceChange]("liubai:appearance-changed")

type settingsWindow struct {
	desktop            *Desktop
	win                *mygo.Window
	inited             bool
	tab                *ui.Signal[int]
	recording          *ui.Signal[bool]
	errors             [4]*ui.Signal[error]
	appearance         *ui.Signal[Appearance]
	autoIdx            *ui.Signal[int]
	lightTheme         *ui.Signal[string]
	darkTheme          *ui.Signal[string]
	fontSize           *ui.Signal[int]
	lineWidth          *ui.Signal[string]
	displayedID        *ui.Signal[string]
	displayed          *ui.Memo[*ui.Theme]
	clock              *ui.Signal[time.Time]
	captureEnabled     *ui.Signal[bool]
	captureShortcut    *ui.Signal[string]
	captureOpenAtLogin *ui.Signal[bool]
	captureError       *ui.Signal[string]
	localePref         *ui.Signal[string]
	localeSig          *ui.Signal[string]
	agentEnabled       *ui.Signal[bool]
	installGen         *ui.Signal[int] // bumped when installation state may have changed
	agentErr           *ui.Signal[error]
	agentChanges       *ui.Signal[[]AgentChangeView]
	undoNotes          *ui.Signal[map[string]agentUndoNote] // what undoing a change from the Agent tab said, by change
}

func autoModeIndex(auto string) int {
	switch auto {
	case "system":
		return 1
	case "hours":
		return 2
	case "seasons":
		return 3
	default:
		return 0
	}
}

func normalizedFontSize(n int) int {
	if n == 0 {
		return 18
	}
	return n
}

func normalizedLineWidth(w string) string {
	if w == "" {
		return "normal"
	}
	return w
}

// ensureInit constructs the settings window's reactive signals from the current
// workspace state before any view or test inspects them.
func (sw *settingsWindow) ensureInit() {
	if sw.inited {
		return
	}
	sw.desktop.w.mu.Lock()
	p := sw.desktop.w.appearance
	pref := sw.desktop.w.localePreference
	sw.desktop.w.mu.Unlock()
	status := sw.desktop.GetCaptureSettings()

	sw.tab = ui.NewSignal(0)
	sw.recording = ui.NewSignal(false)
	for i := range sw.errors {
		sw.errors[i] = ui.NewSignalFunc[error](nil, nil)
	}
	sw.appearance = ui.NewSignal(p)
	sw.autoIdx = ui.NewSignal(autoModeIndex(p.Auto))
	sw.lightTheme = ui.NewSignal(p.LightTheme)
	sw.darkTheme = ui.NewSignal(p.DarkTheme)
	sw.fontSize = ui.NewSignal(normalizedFontSize(p.FontSize))
	sw.lineWidth = ui.NewSignal(normalizedLineWidth(p.LineWidth))
	sw.displayedID = ui.NewSignal("")
	sw.clock = ui.NewSignal(time.Now())
	sw.captureEnabled = ui.NewSignal(status.Settings.Enabled)
	sw.captureShortcut = ui.NewSignal(status.Settings.Shortcut)
	sw.captureOpenAtLogin = ui.NewSignal(status.Settings.OpenAtLogin)
	sw.captureError = ui.NewSignal(status.Error)
	sw.localePref = ui.NewSignal(pref)
	sw.localeSig = ui.NewSignal(sw.locale())
	sw.agentEnabled = ui.NewSignal(sw.desktop.w.AgentEnabled())
	sw.installGen = ui.NewSignal(0)
	sw.agentErr = ui.NewSignalFunc(sw.desktop.agentError(), nil)
	sw.agentChanges = ui.NewSignalFunc(sw.desktop.w.AgentChanges(), nil)
	sw.undoNotes = ui.NewSignalFunc(map[string]agentUndoNote(nil), nil)
	sw.inited = true
}

func (sw *settingsWindow) syncAppearance(p Appearance) {
	sw.appearance.Set(p)
	sw.autoIdx.Set(autoModeIndex(p.Auto))
	sw.lightTheme.Set(p.LightTheme)
	sw.darkTheme.Set(p.DarkTheme)
	sw.fontSize.Set(normalizedFontSize(p.FontSize))
	sw.lineWidth.Set(normalizedLineWidth(p.LineWidth))
}

func (sw *settingsWindow) syncCapture() {
	status := sw.desktop.GetCaptureSettings()
	sw.captureEnabled.Set(status.Settings.Enabled)
	sw.captureShortcut.Set(status.Settings.Shortcut)
	sw.captureOpenAtLogin.Set(status.Settings.OpenAtLogin)
	sw.captureError.Set(status.Error)
}

func (sw *settingsWindow) syncLocale() {
	sw.desktop.w.mu.Lock()
	pref := sw.desktop.w.localePreference
	sw.desktop.w.mu.Unlock()
	sw.localePref.Set(pref)
	sw.localeSig.Set(sw.locale())
}

func (sw *settingsWindow) syncAgent() {
	sw.agentEnabled.Set(sw.desktop.w.AgentEnabled())
	sw.agentErr.Set(sw.desktop.agentError())
	sw.agentChanges.Set(sw.desktop.w.AgentChanges())
}

func (sw *settingsWindow) refresh() {
	sw.ensureInit()
	sw.desktop.w.mu.Lock()
	p := sw.desktop.w.appearance
	sw.desktop.w.mu.Unlock()
	sw.syncAppearance(p)
	sw.syncCapture()
	sw.syncLocale()
	sw.syncAgent()
}

func (sw *settingsWindow) refreshAppearance() {
	sw.ensureInit()
	sw.desktop.w.mu.Lock()
	p := sw.desktop.w.appearance
	sw.desktop.w.mu.Unlock()
	sw.syncAppearance(p)
}

func (sw *settingsWindow) refreshAgent() {
	sw.ensureInit()
	sw.syncAgent()
}

func (sw *settingsWindow) shownTheme() ui.Theme {
	if sw.displayed == nil {
		return ui.Theme{}
	}
	return *sw.displayed.Peek()
}

// ShowSettings is also called from the WebView bridge; window state belongs
// to the main thread, including creating, reusing and closing the window.
func (d *Desktop) ShowSettings(tab string) {
	if d.native == nil || d.win == nil {
		return
	}
	d.win.Update(func() {
		if d.settings == nil {
			d.settings = &settingsWindow{desktop: d}
		}
		sw := d.settings
		sw.open(tab)
		if sw.win == nil {
			sw.win = mygo.NewWindow(mygo.WindowOptions{
				Title: sw.text("fSettingsTitle"), Content: ui.View(sw.view),
				Width: 720, Height: 760, MinWidth: 640, MinHeight: 500,
			})
			sw.win.OnClosed(func() {
				sw.win = nil
				if sw.recording != nil {
					sw.recording.Set(false)
				}
			})
		}
		sw.win.Show()
		sw.win.Focus()
	})
}

// open readies sw to be shown again, at the tab named tab when there is one:
// a shortcut is no longer being recorded, the Agent tab looks again at what
// is installed, and what it said of the clicks before is gone.
func (sw *settingsWindow) open(tab string) {
	sw.ensureInit()
	switch tab {
	case "appearance":
		sw.tab.Set(0)
	case "capture":
		sw.tab.Set(1)
	case "language":
		sw.tab.Set(2)
	case "agent":
		sw.tab.Set(3)
	}
	sw.recording.Set(false)
	sw.errors[3].Set(nil)
	sw.undoNotes.Set(nil)
	sw.installGen.Set(sw.installGen.Peek() + 1)
	sw.refresh()
}

func (sw *settingsWindow) locale() string { return sw.desktop.locale() }

func (sw *settingsWindow) text(key string) string {
	return sw.textIn(sw.locale(), key)
}

func (sw *settingsWindow) textIn(locale, key string) string {
	return locales.Catalog.Format(locale, key, nil)
}

func (sw *settingsWindow) view() {
	sw.ensureInit()
	c := ui.Current()
	// Compute the displayed palette from the window's own Theme() before
	// ui.Themed so c.Theme().Dark continues to track system appearance.
	currentThemeID := ui.NewMemo(func() string {
		return resolveAppearanceTheme(sw.appearance.Get(), sw.clock.Get(), c.Theme().Dark)
	})
	sw.displayed = ui.NewMemo(func() *ui.Theme {
		nt := nativeThemes[currentThemeID.Get()].withPreferences(c.Preferences())
		return &nt.Theme
	})
	ui.Watch(currentThemeID.Get, func(id, _ string) {
		sw.displayedID.Set(id)
	})
	ui.Effect(func() {
		auto := sw.appearance.Get().Auto
		if auto != "hours" && auto != "seasons" {
			return
		}
		sw.clock.Get()
		cancel := c.After(time.Minute, func() {
			sw.clock.Set(time.Now())
		})
		ui.OnCleanup(cancel)
	})

	ui.Themed(sw.displayed).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(20)).Children(func() {
		ui.DynamicOn(sw.localeSig.Get, func(locale string) {
			m := locales.In(locale)
			ui.Tabs(sw.tab, sw.textIn(locale, "fAppearance"), m.FQuickNote(), m.FLanguage(), m.FAgent()).OnChange(func() {
				sw.recording.Set(false)
			})
			ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
					ui.DynamicOn(sw.tab.Get, func(tab int) {
						switch tab {
						case 0:
							sw.appearanceView(locale, m, currentThemeID)
						case 1:
							sw.captureView(locale, m)
						case 2:
							sw.languageView(m)
						case 3:
							sw.agentView(locale, m)
						}
						// The Agent tab says what went wrong beside what was clicked
						// (agentView): below its log, it would be out of sight.
						if tab != 3 {
							errSig := sw.errors[tab]
							ui.Show(func() bool { return errSig.Get() != nil }, func() {
								ui.Text(func() string { return errorIn(errSig.Get(), locale) }).
									Style(s.TextColor(s.Palette.Danger))
							})
						}
					})
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text(m.FChangesApplyImmediatelyYourDocumentAndEditingPositionAre()).
					Style(s.Grow(1), s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }), s.TextColor(s.Palette.TextMuted))
				ui.Link(m.FFeedback(), feedbackURL).
					Style(s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }))
			})
		})
	})

	closeSettings := func() {
		if !sw.recording.Peek() && sw.win != nil {
			sw.win.Close()
		}
	}
	ui.Shortcut(0, ui.KeyEscape, closeSettings)
	ui.Shortcut(ui.Cmd, ui.KeyW, closeSettings)
}

func (sw *settingsWindow) saveAppearance(change AppearanceChange) {
	updated, err := sw.desktop.UpdateAppearance(change)
	sw.errors[0].Set(err)
	if err == nil {
		sw.syncAppearance(updated)
		if sw.desktop.native != nil && sw.desktop.win != nil {
			_ = appearanceChanged.Emit(sw.desktop.win, change)
		}
		return
	}
	sw.desktop.w.mu.Lock()
	current := sw.desktop.w.appearance
	sw.desktop.w.mu.Unlock()
	sw.syncAppearance(current)
}

func (sw *settingsWindow) chooseTheme(id string) {
	off := "off"
	sw.saveAppearance(AppearanceChange{Theme: &id, Auto: &off})
}

type settingsOption[T comparable] struct {
	value T
	label string
}

// SelectBase keeps stable stored IDs separate from translated labels.
func settingsSelect[T comparable](value *ui.Signal[T], accessibilityLabel string, options []settingsOption[T], onChange func(T)) {
	label := ui.NewMemo(func() string {
		cur := value.Get()
		for _, option := range options {
			if option.value == cur {
				return option.label
			}
		}
		return ""
	})
	sel := ui.SelectBase(value)
	sel.Trigger.Label(accessibilityLabel).Value(label).OnChange(func() {
		onChange(value.Peek())
	}).Style(
		s.Width(s.Fill), s.Padding(8, 12), s.Radius(6),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Text(label).Style(s.Grow(1))
		ui.Icon(settingsChevron).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Role(ui.RoleMenu).Style(
			s.Padding(4), s.Radius(6),
			s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		)
		// MyGo 0.10+ keeps an attached popup within the room the window has,
		// so a list longer than that, such as the dark themes in a small
		// window or with larger text, scrolls inside the panel instead of
		// spilling past it. The ScrollView shrinks to the panel by default.
		// Screen readers skip it and find the options in the menu, as in
		// MyGo's own Select; an option still scrolls into view on request.
		ui.ScrollView().Role(ui.RoleNone).Children(func() {
			for _, option := range options {
				sel.Item(option.value).Role(ui.RoleMenuItemRadio).Label(option.label).Style(
					s.Padding(8, 12), s.Radius(6),
					s.Focused(s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText)),
				).Children(func() { ui.Text(option.label) })
			}
		})
	})
}

func (sw *settingsWindow) captureView(locale string, m locales.Messages) {
	shortcutLabel := ui.NewMemo(func() string {
		if sw.recording.Get() {
			return m.FPressAShortcut()
		}
		return displaySettingsShortcut(sw.captureShortcut.Get())
	})
	ui.Form(func() {
		ui.Field(m.FEnableQuickNote(), func() {
			ui.Switch(sw.captureEnabled, "").OnChange(sw.saveCapture)
		})
		ui.Field(m.FKeyboardShortcut(), func() {
			ui.Button("").Style(s.Width(s.Fill)).
				Value(shortcutLabel).
				OnClick(func() { sw.recording.Set(true) }).
				OnKey(sw.recordShortcut).
				OnFocus(func(focused bool) {
					if !focused {
						sw.recording.Set(false)
					}
				}).
				Children(func() {
					ui.Text(shortcutLabel).Style(s.NoWrap(true), s.MaxLines(1))
				})
		}).Error(sw.captureError)
		ui.Field(sw.textIn(locale, "fLaunchAtLogin"), func() {
			ui.Switch(sw.captureOpenAtLogin, "").OnChange(sw.saveCapture)
		}).Description(m.FOpenLiubaiInTheBackgroundAtLogin())
	})
	ui.Text(m.FUseTheShortcutInAnyAppToWriteA(displaySettingsShortcut("CmdOrCtrl+Enter"))).
		Style(s.TextColor(s.Palette.TextMuted))
}

func (sw *settingsWindow) saveCapture() {
	p := sw.desktop.GetCaptureSettings().Settings
	p.Enabled = sw.captureEnabled.Peek()
	p.OpenAtLogin = sw.captureOpenAtLogin.Peek()
	sw.errors[1].Set(sw.desktop.SetCaptureSettings(p))
	sw.syncCapture()
}

func (sw *settingsWindow) recordShortcut(ev ui.KeyEvent) bool {
	sw.ensureInit()
	if !sw.recording.Peek() {
		return false
	}
	// MyGo sends every key to OnKey, keys it names neither by Code
	// nor by Key too, as one an input method keeps from the application: not a
	// shortcut, and recording goes on for the one the user means to press. A
	// key of a non-US layout it names only by position (Physical) still is.
	if ev.Key == ui.KeyUnknown && ev.Physical == ui.KeyUnknown && ev.Code == ui.CodeUnknown {
		return true
	}
	if ev.Key == ui.KeyEscape {
		sw.recording.Set(false)
		return true
	}
	if ev.Key == ui.KeyTab && ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
		sw.recording.Set(false)
		return false
	}
	if shortcut := settingsShortcut(ev); shortcut != "" {
		p := sw.desktop.GetCaptureSettings().Settings
		p.Shortcut = shortcut
		sw.errors[1].Set(sw.desktop.SetCaptureSettings(p))
		sw.syncCapture()
		sw.recording.Set(false)
	}
	return true
}

func settingsShortcut(ev ui.KeyEvent) string {
	if ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
		return ""
	}
	// MyGo's Code names the key by its position, whatever the layout
	// types, even where Physical and Key are unknown. The older fields
	// remain for backends that report no code.
	name := shortcutCodeName(ev.Code)
	if name == "" {
		key := ev.Physical
		if key == ui.KeyUnknown {
			key = ev.Key
		}
		name = shortcutKeyName(key)
	}
	if name == "" {
		return ""
	}
	var parts []string
	for _, mod := range []struct {
		mask ui.Modifiers
		name string
	}{{ui.Ctrl, "Ctrl"}, {ui.Alt, "Alt"}, {ui.Super, "Cmd"}, {ui.Shift, "Shift"}} {
		if ev.Mods&mod.mask != 0 {
			parts = append(parts, mod.name)
		}
	}
	return strings.Join(append(parts, name), "+")
}

// shortcutCodeName names a key by its position on the keyboard
// (KeyEvent.Code), "" for one no accelerator can name.
func shortcutCodeName(code ui.KeyCode) string {
	switch {
	case code >= ui.CodeKeyA && code <= ui.CodeKeyZ:
		return string(rune('A' + code - ui.CodeKeyA))
	case code >= ui.CodeDigit1 && code <= ui.CodeDigit9:
		return strconv.Itoa(int(code-ui.CodeDigit1) + 1)
	case code == ui.CodeDigit0:
		// Codes are USB HID usages: 0 follows 9, not leads it.
		return "0"
	case code >= ui.CodeF1 && code <= ui.CodeF12:
		return "F" + strconv.Itoa(int(code-ui.CodeF1)+1)
	}
	return map[ui.KeyCode]string{
		ui.CodeSpace: "Space", ui.CodeEnter: "Enter", ui.CodeTab: "Tab",
		ui.CodeBackspace: "Backspace", ui.CodeDelete: "Delete", ui.CodeInsert: "Insert",
		ui.CodeArrowUp: "Up", ui.CodeArrowDown: "Down", ui.CodeArrowLeft: "Left", ui.CodeArrowRight: "Right",
		ui.CodeHome: "Home", ui.CodeEnd: "End", ui.CodePageUp: "PageUp", ui.CodePageDown: "PageDown",
		ui.CodeMinus: "-", ui.CodeEqual: "=", ui.CodeComma: ",", ui.CodePeriod: ".",
		ui.CodeSlash: "/", ui.CodeSemicolon: ";", ui.CodeQuote: "'", ui.CodeBracketLeft: "[",
		ui.CodeBracketRight: "]", ui.CodeBackslash: "\\", ui.CodeBackquote: "`",
	}[code]
}

// shortcutKeyName names a key by position on an ANSI US keyboard
// (KeyEvent.Physical) or, where the platform reports none, by the key
// the active layout types (KeyEvent.Key).
func shortcutKeyName(key ui.Key) string {
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		return string(rune('A' + key - ui.KeyA))
	case key >= ui.Key0 && key <= ui.Key9:
		return string(rune('0' + key - ui.Key0))
	case key >= ui.KeyF1 && key <= ui.KeyF12:
		return "F" + strconv.Itoa(int(key-ui.KeyF1)+1)
	}
	return map[ui.Key]string{
		ui.KeySpace: "Space", ui.KeyEnter: "Enter", ui.KeyTab: "Tab",
		ui.KeyBackspace: "Backspace", ui.KeyDelete: "Delete", ui.KeyInsert: "Insert",
		ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
		ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
		ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".",
		ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[",
		ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
	}[key]
}

func displaySettingsShortcut(shortcut string) string {
	if runtime.GOOS == "darwin" {
		return strings.NewReplacer("CmdOrCtrl", "⌘", "Ctrl", "⌃", "Alt", "⌥", "Cmd", "⌘", "Shift", "⇧", "Enter", "↵", "+", "").Replace(shortcut)
	}
	return strings.ReplaceAll(strings.ReplaceAll(shortcut, "CmdOrCtrl", "Ctrl"), "Cmd", "Win")
}

func (sw *settingsWindow) languageView(m locales.Messages) {
	ui.Form(func() {
		ui.Field(m.FLanguage(), func() {
			settingsSelect(sw.localePref, m.FLanguage(), []settingsOption[string]{
				{"", m.FLanguageSystem()}, {"zh-Hans", m.FLanguageChinese()}, {"en", m.FLanguageEnglish()},
			}, func(tag string) {
				sw.errors[2].Set(sw.desktop.SetLocale(tag))
				sw.syncLocale()
			})
		})
	})
}
