package main

import (
	"net/url"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"tea/locales"
)

const reportRepoURL = "https://github.com/wid4t/tea"

// reportProblem opens a new issue of Tea's repository in the browser,
// titled title, with details and what any report needs: the version and
// the system. The person reads it and sends it, or not.
func (a *app) reportProblem(title, details string) {
	a.services.OpenURL(reportURL(title, details))
}

// reportURL is the address of a new issue of title, its body details and
// the version and system Tea runs on.
func reportURL(title, details string) string {
	body := "Tea (based on Mayoi) " + appVersion() + " on " + runtime.GOOS + "/" + runtime.GOARCH + "\n\n"
	if details != "" {
		body += details + "\n\n"
	}
	body += "What did you do, and what did you expect to happen?\n"
	q := url.Values{"title": {title}, "body": {body}}
	return reportRepoURL + "/issues/new?" + q.Encode()
}

// reportFromMenu is Help → Report a Problem…: an issue with nothing filled
// in but the version and the system.
func (a *app) reportFromMenu() { a.reportProblem("", "") }

// showAbout is Help → About Tea…: a dialog of who maintains Tea and
// the version running, drawn over the window in the active theme.
func (a *app) showAbout() {
	a.about = true
	a.invalidate()
}

// aboutView draws the About Tea dialog over the window, themed as the
// floating dialogs are, and closes on a click outside it or Escape.
func (a *app) aboutView(c *ui.Context) {
	if !a.about {
		return
	}
	p := a.pal
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).Modal()
		back.Children(func() {
			box := a.floating(c, ui.Column(c).Width(380).MaxWidthPercent(92).Padding(20, 20).Gap(14).Radius(10), true).
				Role(ui.RoleDialog).Label("About " + mygo.App.Name())
			box.Children(func() {
				ui.Text(c, mygo.App.Name()).FontSize(16).FontWeight(700).TextColor(p.text)
				ui.Column(c).Gap(6).Children(func() {
					aboutRow(c, p, "Maintained by", "widat")
					aboutRow(c, p, "Version", appVersion())
				})
				ui.Row(c).Justify(ui.End).Children(func() {
					ok := ui.PrimaryButton(c, "OK").AutoFocus()
					if ok.Clicked() {
						a.about = false
					}
				})
			})
			if box.PressedOutside() || back.OverlayShortcut(0, ui.KeyEscape) {
				a.about = false
			}
		})
	})
}

// aboutRow is a label and its value, as a row of the About dialog.
func aboutRow(c *ui.Context, p *palette, label, value string) {
	ui.Row(c).Gap(8).Children(func() {
		ui.Text(c, label+":").FontSize(12.5).TextColor(p.muted)
		ui.Text(c, value).FontSize(12.5).TextColor(p.text)
	})
}

// dialogFailed tells that a file dialog could not open, with why, and
// offers to report it.
func (a *app) dialogFailed(err error) {
	reason := strings.TrimPrefix(err.Error(), "mygo: ")
	a.tell(note{message: locales.NoteDialogFailed(reason), label: locales.ReportProblem(), action: func() {
		a.reportProblem("The file dialog could not open", "Error: "+reason)
	}})
}
