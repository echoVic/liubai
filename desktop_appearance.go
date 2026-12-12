package main

import (
	"strconv"

	"liubai/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Lucide check and chevron-down, matching the editor's icon strokes.
var settingsCheck = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m20 6-11 11-5-5"/></svg>`))
var settingsChevron = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg>`))

var themeTextKeys = map[string][3]string{
	"dawn": {"fDawn", "fDawnCaption", "fHourMao"}, "paper": {"fPaper", "fPaperCaption", "fHourWu"},
	"warm": {"fWarm", "fWarmCaption", "fHourShen"}, "lamp": {"fLamplight", "fLamplightCaption", "fHourXu"},
	"ink": {"fInk", "fInkCaption", "fHourHai"}, "moon": {"fMoonlight", "fMoonlightCaption", "fHourZi"},
	"mist": {"fMist", "fMistCaption", "fSpring"}, "lotus": {"fLotus", "fLotusCaption", "fSummer"},
	"autumn": {"fAutumn", "fAutumnCaption", "fAutumnSeason"}, "moonwhite": {"fMoonWhite", "fMoonWhiteCaption", "fWinter"},
	"indigo": {"fIndigo", "fIndigoCaption", "fNight"},
	"github": {"fGithub", "fGithubCaption", "fStudioGithubTag"}, "solar": {"fSolar", "fSolarCaption", "fStudioSolarTag"},
	"solare": {"fSolare", "fSolareCaption", "fStudioSolareTag"}, "monokai": {"fMonokai", "fMonokaiCaption", "fStudioMonokaiTag"},
	"nord":    {"fNord", "fNordCaption", "fStudioNordTag"},
	"onedark": {"fOnedark", "fOnedarkCaption", "fStudioOnedarkTag"}, "dracula": {"fDracula", "fDraculaCaption", "fStudioDraculaTag"},
	"catppuccin": {"fCatppuccin", "fCatppuccinCaption", "fStudioCatppuccinTag"}, "gruvbox": {"fGruvbox", "fGruvboxCaption", "fStudioGruvboxTag"},
	"rosepine": {"fRosepine", "fRosepineCaption", "fStudioRosepineTag"}, "onelight": {"fOnelight", "fOnelightCaption", "fStudioOnelightTag"},
	"ghdark":   {"fGhdark", "fGhdarkCaption", "fStudioGhdarkTag"},
	"catlight": {"fCatlight", "fCatlightCaption", "fStudioCatlightTag"}, "gruvlite": {"fGruvlite", "fGruvliteCaption", "fStudioGruvliteTag"},
}

func (sw *settingsWindow) themeOptions(locale string, dark bool) []settingsOption[string] {
	var options []settingsOption[string]
	for _, theme := range themes {
		if theme.Dark == dark {
			options = append(options, settingsOption[string]{theme.ID, sw.textIn(locale, themeTextKeys[theme.ID][0])})
		}
	}
	return options
}

func (sw *settingsWindow) appearanceView(locale string, m locales.Messages, currentThemeID *ui.Memo[string]) {
	c := ui.Current()
	size := c.Size()

	ui.RadioGroup(func() {
		sw.themeCards(locale, "hours", m.FHours(), m.FOnePageInTheChangingLightOfADay(), currentThemeID)
		sw.themeCards(locale, "seasons", m.FSeasons(), m.FTheColoursOfTheYear(), currentThemeID)
		sw.themeCards(locale, "studio", m.FStudio(), m.FThemesForCodingAndNotes(), currentThemeID)
	}).Label(m.FTheme()).Style(s.Width(s.Fill), s.Gap(20))

	ui.Divider().Style(s.Width(s.Fill))

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Gap(16), s.Dynamic(func() s.Attr {
			if size.Get().Width < 700*c.Preferences().TextScale {
				return s.Of(s.Direction(s.Vertical), s.Align(s.Stretch))
			}
			return s.Of(s.Direction(s.Horizontal), s.Align(s.Center))
		})).Children(func() {
			ui.Text(m.FSwitchAutomatically()).Style(s.Grow(1))
			options := []settingsOption[string]{
				{"off", m.FOff()}, {"system", m.FFollowSystem()},
				{"hours", m.FFollowTheHours()}, {"seasons", m.FFollowTheSeasons()},
			}
			segments := ui.SegmentedBase(sw.autoIdx)
			segments.Group.Label(m.FSwitchAutomatically()).OnChange(func() {
				auto := options[sw.autoIdx.Peek()].value
				cur := currentThemeID.Peek()
				sw.saveAppearance(AppearanceChange{Auto: &auto, Theme: &cur})
			}).Style(
				s.Padding(3), s.Gap(2), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				s.Background(func() s.Color { return nativeThemes[currentThemeID.Get()].muted }),
				s.Dynamic(func() s.Attr {
					w, scale := size.Get().Width, c.Preferences().TextScale
					switch {
					case w < 560*scale:
						return s.Of(s.Width(s.Fill), s.Wrap(true))
					case w < 700*scale:
						return s.Width(s.Fill)
					default:
						return s.Attr{}
					}
				}),
			).Children(func() {
				for _, option := range options {
					segments.Segment().Label(option.label).Style(
						s.Padding(7, 10), s.Radius(5), s.TextColor(s.Palette.TextMuted),
						// The ring shows the choice where the theme gives the
						// segment and the track one colour, as on the page.
						s.Checked(
							s.Background(s.Palette.Background),
							s.TextColor(s.Palette.Text),
							s.Shadow(s.BoxShadow{Spread: 1, Color: s.Palette.Accent, Inset: true}),
						),
						s.Dynamic(func() s.Attr {
							if w := size.Get().Width; w < 560*c.Preferences().TextScale {
								return s.Width((w - 48 - 6 - 2) / 2)
							}
							return s.Attr{}
						}),
					).Children(func() { ui.Text(option.label).Style(s.SingleLine(true)) })
				}
			})
		})
		autoDescs := map[string]string{
			"off":     sw.textIn(locale, "fAlwaysUseTheSelectedTheme"),
			"system":  sw.textIn(locale, "fChooseAThemeForLightAndDarkMode"),
			"hours":   sw.textIn(locale, "fHoursSchedule"),
			"seasons": sw.textIn(locale, "fSeasonsSchedule"),
		}
		ui.Text(func() string { return autoDescs[sw.appearance.Get().Auto] }).Style(
			s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }),
			s.TextColor(s.Palette.TextMuted),
		)
	})

	ui.Show(func() bool { return sw.appearance.Get().Auto == "system" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(24)).Children(func() {
			for _, pair := range []struct {
				label string
				dark  bool
			}{{m.FLightMode(), false}, {m.FDarkMode(), true}} {
				ui.Column().Style(s.Grow(1), s.Gap(8)).Children(func() {
					ui.Text(pair.label)
					if pair.dark {
						settingsSelect(sw.darkTheme, pair.label, sw.themeOptions(locale, true), func(v string) {
							sw.saveAppearance(AppearanceChange{DarkTheme: &v})
						})
					} else {
						settingsSelect(sw.lightTheme, pair.label, sw.themeOptions(locale, false), func(v string) {
							sw.saveAppearance(AppearanceChange{LightTheme: &v})
						})
					}
				})
			}
		})
	})

	ui.Box().Style(s.Width(s.Fill), s.Gap(24), s.Dynamic(func() s.Attr {
		if size.Get().Width < 560*c.Preferences().TextScale {
			return s.Direction(s.Vertical)
		}
		return s.Direction(s.Horizontal)
	})).Children(func() {
		ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text(m.FFontSize()).Style(s.Grow(1))
			ui.Box().Style(s.Width(func() float32 { return 72 * c.Preferences().TextScale })).Children(func() {
				var sizes []settingsOption[int]
				for size := 15; size <= 22; size++ {
					sizes = append(sizes, settingsOption[int]{size, strconv.Itoa(size)})
				}
				settingsSelect(sw.fontSize, m.FBodyFontSize(), sizes, func(v int) {
					sw.saveAppearance(AppearanceChange{FontSize: &v})
				})
			})
		})
		ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text(m.FLineWidth()).Style(s.Grow(1))
			ui.Box().Style(s.Width(func() float32 { return 140 * c.Preferences().TextScale })).Children(func() {
				settingsSelect(sw.lineWidth, m.FBodyLineWidth(), []settingsOption[string]{
					{"normal", m.FComfortable()}, {"wide", m.FWide()}, {"full", m.FFullWidth()},
				}, func(v string) {
					sw.saveAppearance(AppearanceChange{LineWidth: &v})
				})
			})
		})
	})
}

func (sw *settingsWindow) themeCards(locale, series, title, subtitle string, currentThemeID *ui.Memo[string]) {
	c := ui.Current()
	size := c.Size()
	cardWidth := ui.NewMemo(func() float32 {
		width, scale := size.Get().Width, c.Preferences().TextScale
		columns := 6
		if series == "seasons" {
			columns = 5
		} else if series == "studio" {
			columns = 4
		}
		if width < 640*scale {
			columns = 3
		}
		return (width - 48 - 8*float32(columns-1)) / float32(columns)
	})

	hoveredID := ui.NewSignal("")
	focusedID := ui.NewSignal("")
	captions := map[string]string{}

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text(title).Style(s.FontSize(func() float32 { return 15 * c.Preferences().TextScale }), s.FontWeight(s.Bold))
			ui.Text(subtitle).Style(s.TextColor(s.Palette.TextMuted))
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			for _, theme := range themes {
				if theme.Series != series {
					continue
				}
				themeID := theme.ID
				keys := themeTextKeys[themeID]
				name, note, tag := sw.textIn(locale, keys[0]), sw.textIn(locale, keys[1]), sw.textIn(locale, keys[2])
				captions[themeID] = name + " · " + note
				nt := nativeThemes[themeID]
				isSelected := ui.NewMemo(func() bool { return currentThemeID.Get() == themeID })

				card := ui.RadioBase(sw.displayedID, themeID).Label(name).Description(note).
					OnClick(func() { sw.chooseTheme(themeID) }).
					OnHover(func(in bool) {
						if in {
							hoveredID.Set(themeID)
						} else if hoveredID.Peek() == themeID {
							hoveredID.Set("")
						}
					}).
					OnFocus(func(in bool) {
						if in {
							focusedID.Set(themeID)
						} else if focusedID.Peek() == themeID {
							focusedID.Set("")
						}
					}).
					Style(
						s.Direction(s.Vertical), s.Width(cardWidth),
						s.Height(func() float32 { return 96 * c.Preferences().TextScale }),
						s.Radius(9), s.Overflow(s.Clip), s.Background(nt.Surface), s.TextColor(nt.Text), s.BorderWidth(1),
						s.Dynamic(func() s.Attr {
							if isSelected.Get() {
								// Doubled inside the border, so the content stays put.
								return s.Of(s.BorderColor(nt.Accent), s.Shadow(s.BoxShadow{Spread: 1, Color: nt.Accent, Inset: true}))
							}
							if hoveredID.Get() == themeID {
								return s.BorderColor(nt.Accent)
							}
							return s.BorderColor(nt.withPreferences(c.Preferences()).Border)
						}),
					)
				card.Children(func() {
					if series == "hours" {
						ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Padding(0, 0, 6, 0)).Children(func() {
							ui.Text(tag).Style(s.Font(nt.font), s.FontSize(func() float32 { return 28 * c.Preferences().TextScale }))
							ui.Text(name).Style(s.Font(nt.font), s.FontSize(func() float32 { return 13 * c.Preferences().TextScale }), s.SingleLine(true))
						})
					} else {
						titleSize := float32(21)
						if locale == "en" {
							titleSize = 17
						}
						ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 16), s.Gap(8)).Children(func() {
							ui.Text(name).Style(s.Font(nt.font), s.FontSize(func() float32 { return titleSize * c.Preferences().TextScale }), s.FontWeight(s.Bold), s.Grow(1))
							// The name can reach the card's right edge (Catppuccin
							// Latte), so the check sits beside the short tag.
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(tag).Style(
									s.Font(nt.font), s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }),
									s.TextColor(func() s.Color { return nt.withPreferences(c.Preferences()).TextMuted }),
									s.Grow(1),
								)
								ui.Show(isSelected, func() {
									ui.Icon(settingsCheck).Style(s.Width(14), s.Height(14), s.TextColor(nt.Accent))
								}, func() {
									ui.Box().Style(s.Width(14), s.Height(14))
								})
							})
						})
					}
				})
				card.DrawOver(func(p *ui.Painter, r ui.Rect) {
					if series == "hours" {
						p.Fill(ui.Rect{X: r.X + (r.W-32)/2, Y: r.Y + r.H - 10, W: 32, H: 2}, nt.Accent, 1)
					} else {
						p.Clip(r, 9, func() {
							p.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: 4, H: r.H - 2}, nt.Accent, 0)
						})
					}
					if isSelected.Peek() && series == "hours" {
						p.Icon(settingsCheck, ui.Rect{X: r.X + r.W - 22, Y: r.Y + 8, W: 14, H: 14}, nt.Accent)
					}
				})
				if series == "hours" {
					ui.Effect(func() {
						isSelected.Get()
						card.Repaint()
					})
				}
			}
		})
		ui.Text(func() string {
			if id := hoveredID.Get(); id != "" {
				return captions[id]
			}
			if id := focusedID.Get(); id != "" {
				return captions[id]
			}
			return captions[currentThemeID.Get()]
		}).Style(
			s.MinHeight(func() float32 { return 18 * c.Preferences().TextScale }),
			s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }),
			s.TextColor(s.Palette.TextMuted),
		)
	})
}
