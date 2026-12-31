package main

import (
	"fmt"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"tea/internal/remote"
)

var (
	debugPlayIcon     = lucide(`<path d="m8 5 11 7-11 7z"/>`)
	debugPauseIcon    = lucide(`<path d="M9 4v16"/><path d="M15 4v16"/>`)
	debugStepOverIcon = lucide(`<path d="M4 9a8 8 0 0 1 14-3l2 2"/><path d="M20 3v5h-5"/><path d="M4 16h16"/><path d="m16 12 4 4-4 4"/>`)
	debugStepInIcon   = lucide(`<path d="M12 3v12"/><path d="m8 11 4 4 4-4"/><path d="M5 20h14"/>`)
	debugStepOutIcon  = lucide(`<path d="M12 17V5"/><path d="m8 9 4-4 4 4"/><path d="M5 20h14"/>`)
	debugDisableIcon  = lucide(`<circle cx="12" cy="12" r="10"/><path d="m5 5 14 14"/>`)
)

func (a *app) debugView(c *ui.Context) {
	p, d := a.pal, &a.debug
	snapshot := a.Breakpoints()
	ui.Column(c.Key("debug-column")).Fill().Background(p.chrome).Children(func() {
		ui.Row(c).Height(30).Padding(0, 6, 0, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Debugger").FontSize(12).FontWeight(700).TextColor(p.text).Grow(1)
			if a.iconButton(c.Key("debug-close"), iconX, "Close debugger", false).Clicked() {
				a.toggleDebugger()
			}
		})
		ui.Row(c).Height(32).Padding(0, 6).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
			if d.session == nil {
				if a.iconButton(c.Key("debug-start"), debugPlayIcon, "Connect", false).Disabled(len(d.configs) == 0).Clicked() {
					a.startDebug()
				}
			} else {
				if a.iconButton(c.Key("debug-stop"), iconStopSquare, "Stop", false).Clicked() {
					a.stopDebug()
				}
				ready := !d.starting && d.session != nil && d.session.client != nil && !d.resuming
				if d.stopped {
					if a.iconButton(c.Key("debug-continue"), debugPlayIcon, "Continue", false).Disabled(!ready).Clicked() {
						a.debugControl("continue")
					}
					if a.iconButton(c.Key("debug-next"), debugStepOverIcon, "Step over", false).Disabled(!ready).Clicked() {
						a.debugControl("next")
					}
					if a.iconButton(c.Key("debug-stepIn"), debugStepInIcon, "Step in", false).Disabled(!ready).Clicked() {
						a.debugControl("stepIn")
					}
					if a.iconButton(c.Key("debug-stepOut"), debugStepOutIcon, "Step out", false).Disabled(!ready).Clicked() {
						a.debugControl("stepOut")
					}
				} else if a.iconButton(c.Key("debug-pause"), debugPauseIcon, "Pause", false).Disabled(!ready).Clicked() {
					a.debugControl("pause")
				}
			}
			ui.Box(c).Grow(1)
			if a.iconButton(c.Key("debug-config-edit"), iconSettings, "Edit debug.json", false).Disabled(a.root == "" || remote.Is(a.root) || a.conn != nil).Clicked() {
				a.openFile(filepath.Join(a.root, ".tea", "debug.json"), true)
			}
			if a.iconButton(c.Key("debug-reload"), iconRefresh, "Reload configurations", false).Disabled(d.session != nil).Clicked() {
				a.loadDebugConfigs()
			}
		})
		ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			label := "No configuration"
			if d.selected < len(d.configs) {
				label = d.configs[d.selected].Name
			}
			button := ui.ButtonBase(c.Key("debug-config-selector")).Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(5).Background(p.surface).
				Label("Debug configuration: " + label).Disabled(d.session != nil || len(d.configs) == 0)
			button.Children(func() {
				ui.Text(c, label).FontSize(11).TextColor(p.text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Icon(c, iconChevronDown).FontSize(10).TextColor(p.muted)
			})
			var choices []aiChatModelChoice
			for i, config := range d.configs {
				choices = append(choices, aiChatModelChoice{name: config.Name, value: fmt.Sprint(i)})
			}
			a.aiChatPicker(c, button, "debug-config", "Debug configuration", "Filter configurations", fmt.Sprint(d.selected), choices, func(value string) {
				for i := range d.configs {
					if value == fmt.Sprint(i) && d.session == nil {
						d.selected = i
						a.invalidate()
						break
					}
				}
			})
		})
		if d.status != "" || d.err != "" || d.breakpointErr != "" {
			ui.Column(c).FillWidth().Padding(2, 12, 6, 12).Gap(3).Children(func() {
				if d.status != "" {
					ui.Text(c, d.status).FontSize(11).TextColor(p.muted)
				}
				if d.err != "" {
					ui.Text(c, d.err).FontSize(11).TextColor(p.danger)
				}
				if d.breakpointErr != "" {
					ui.Text(c, d.breakpointErr).FontSize(11).TextColor(p.danger)
				}
			})
		}
		ui.Row(c).Height(32).Padding(0, 8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.border).Children(func() {
			for _, tab := range []struct {
				label  string
				frames bool
			}{{"Breakpoints", false}, {"Frames", true}} {
				color := p.muted
				if d.framesTab == tab.frames {
					color = p.text
				}
				b := ui.ButtonBase(c.Key("debug-tab-"+tab.label)).Height(28).Padding(0, 8).Radius(5).Label(tab.label)
				if d.framesTab == tab.frames {
					b.Background(p.surface)
				}
				b.Children(func() { ui.Text(c, tab.label).FontSize(11).FontWeight(600).TextColor(color) })
				if b.Clicked() {
					d.framesTab = tab.frames
					a.invalidate()
				}
			}
			ui.Box(c).Grow(1)
			if !d.framesTab {
				label := "Disable all breakpoints"
				if snapshot.Disabled {
					label = "Enable all breakpoints"
				}
				if a.iconToggleButton(c.Key("debug-breakpoints-toggle"), debugDisableIcon, label, snapshot.Disabled).Disabled(len(snapshot.Breakpoints) == 0).Clicked() {
					a.SetBreakpointsDisabled(!snapshot.Disabled)
				}
				if a.iconButton(c.Key("debug-breakpoints-clear"), iconTrash, "Delete all breakpoints", false).Disabled(len(snapshot.Breakpoints) == 0).Clicked() {
					a.present(&confirm{
						title: "Delete all breakpoints?", message: "This removes all breakpoints. This cannot be undone.",
						ok: "Yes", danger: true, centered: true,
						run: a.ClearBreakpoints,
					})
				}
				if d.session != nil && !d.starting {
					if a.iconButton(c.Key("debug-sync"), iconRefresh, "Sync breakpoints", false).Clicked() {
						a.queueDebugBreakpoints(d.session)
					}
				}
			}
		})
		ui.Scroll(c.Key("debug-list")).Grow(2).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(6, 8).Gap(2).Children(func() {
				row := func(key, label string, selected bool, action func()) {
					b := ui.ButtonBase(c.Key(key)).FillWidth().Padding(6, 8).Radius(5).Justify(ui.Start).AlignItems(ui.Center).Label(label).Tooltip(label)
					if selected {
						b.Background(p.surface)
					}
					b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(p.text).SingleLine().Ellipsis("…") })
					if b.Clicked() {
						action()
						a.invalidate()
					}
				}
				if !d.framesTab {
					if len(snapshot.Breakpoints) == 0 {
						ui.Text(c, "No breakpoints").FontSize(11).TextColor(p.muted)
					}
					for i, bp := range snapshot.Breakpoints {
						bp := bp
						label := fmt.Sprintf("%s:%d", bp.Path, bp.Line)
						checked := bp.Enabled
						ui.Row(c.Key(fmt.Sprintf("debug-breakpoint-%d", i))).FillWidth().Justify(ui.Start).AlignItems(ui.Center).Gap(2).Children(func() {
							check := ui.ButtonBase(c.Key(fmt.Sprintf("debug-breakpoint-%d-check", i))).Size(20, 20).Padding(2).
								AlignItems(ui.Center).Justify(ui.Center).Radius(4).Role(ui.RoleCheckBox).
								Label("Enable " + label).Checked(checked).Disabled(snapshot.Disabled)
							if check.Hovered() && !snapshot.Disabled {
								check.Background(p.hover)
							}
							check.Children(func() {
								box := ui.Box(c).Size(12, 12).Radius(3).BorderWidth(1, 1, 1, 1).BorderColor(p.muted).
									Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
								if checked {
									box.Background(p.fill).BorderColor(p.fill)
								}
								box.Children(func() {
									if checked {
										ui.Icon(c, iconCheck).FontSize(10).TextColor(p.fillText)
									}
								})
							})
							if check.Clicked() && !snapshot.Disabled && a.SetBreakpointEnabled(bp.Path, bp.Line, !bp.Enabled) {
								a.invalidate()
							}
							b := ui.ButtonBase(c.Key(fmt.Sprintf("debug-breakpoint-%d-label", i))).Grow(1).MinWidth(0).Padding(5, 4).Radius(5).Justify(ui.Start).AlignItems(ui.Center).Label(label).Tooltip(label)
							b.Children(func() {
								ui.Text(c, label).FontSize(11).TextColor(p.text).SingleLine().Ellipsis("…")
							})
							if b.Clicked() {
								s := d.session
								if s == nil {
									s = &debugSession{root: a.root}
								}
								a.debugNavigate(s, bp.Path, bp.Line, 1)
								a.invalidate()
							}
						})
					}
				} else {
					if len(d.frames) == 0 {
						ui.Text(c, "No stack frames").FontSize(11).TextColor(p.muted)
					}
					for i, frame := range d.frames {
						frame := frame
						row(fmt.Sprintf("debug-frame-%d", i), fmt.Sprintf("%s  %s:%d", frame.Name, filepath.Base(frame.Source.Path), frame.Line), d.frameSelected && d.frameID == frame.ID, func() {
							if s := d.session; s != nil && s.client != nil {
								a.debugSelectFrame(s, s.client, frame, true)
							}
						})
					}
				}
			})
		})
		ui.Row(c).Height(30).Padding(0, 12).AlignItems(ui.Center).BorderWidth(1, 0, 1, 0).BorderColor(p.border).Children(func() {
			ui.Text(c, "Variables").FontSize(11).FontWeight(700).TextColor(p.text)
		})
		ui.Scroll(c.Key("debug-variables")).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(6, 8).Gap(2).Children(func() {
				if len(d.variables) == 0 {
					ui.Text(c, "No variables").FontSize(11).TextColor(p.muted)
				}
				var showVariable func(*debugVariable, string)
				showVariable = func(node *debugVariable, key string) {
					label := node.Name
					if node.Value != "" {
						label += ": " + node.Value
					}
					if node.Reference != 0 {
						if node.open {
							label = "▾ " + label
						} else {
							label = "▸ " + label
						}
					}
					if node.loading {
						label += " …"
					}
					b := ui.ButtonBase(c.Key("debug-variable-"+key)).FillWidth().Padding(5, 8).Radius(5).Justify(ui.Start).AlignItems(ui.Center).Label(label).Tooltip(label)
					b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(p.text).SingleLine().Ellipsis("…") })
					if b.Clicked() {
						if s := d.session; s != nil {
							a.debugToggleVariable(s, node)
						}
					}
					if node.open {
						for i, child := range node.children {
							showVariable(child, fmt.Sprintf("%s-%d", key, i))
						}
					}
				}
				for i, node := range d.variables {
					showVariable(node, fmt.Sprint(i))
				}
			})
		})
	})
}
