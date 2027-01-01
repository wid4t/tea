package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"tea/internal/bg"
	"tea/internal/lsp"
	"tea/internal/vfs"
)

type callRow struct {
	label    string
	uri      string
	span     lsp.Range
	children []int
	site     bool
}

func appendCallRows(rows []callRow, root string, item lsp.CallHierarchyItem, siteURI string, ranges []lsp.Range) []callRow {
	if item.Name == "" || serverPath(root, item.URI) == "" {
		return rows
	}
	parent := len(rows)
	rows = append(rows, callRow{label: item.Name, uri: item.URI, span: item.SelectionRange})
	if path := serverPath(root, siteURI); path != "" {
		for _, site := range ranges {
			rows[parent].children = append(rows[parent].children, len(rows))
			rows = append(rows, callRow{label: fmt.Sprintf("%s:%d", filepath.Base(path), site.Start.Line+1), uri: siteURI, span: site, site: true})
		}
	}
	return rows
}

// outgoingCallPath accepts only definitions inside a workspace root.
func outgoingCallPath(roots []string, uri string) string {
	if len(roots) == 0 || roots[0] == "" {
		return ""
	}
	path := serverPath(roots[0], uri)
	if !pathWithin(roots, path) {
		return ""
	}
	return path
}

func appendOutgoingCallRow(rows []callRow, roots []string, item lsp.CallHierarchyItem, callerURI string, ranges []lsp.Range) []callRow {
	if item.Name == "" || outgoingCallPath(roots, item.URI) == "" {
		return rows
	}
	if len(ranges) > 0 && serverPath(roots[0], callerURI) != "" {
		return append(rows, callRow{label: item.Name, uri: callerURI, span: ranges[0]})
	}
	return append(rows, callRow{label: item.Name, uri: item.URI, span: item.SelectionRange})
}

type callHierarchyState struct {
	asked    int
	title    string
	root     string
	rows     []callRow
	list     ui.OutlineState[int]
	row      int
	closed   bool
	incoming bool
	source   *editor
	position lsp.Position
	outgoing bool
}

func incomingCallTitle(rows []callRow) string {
	type line struct {
		uri string
		at  int
	}
	lines := make(map[line]bool)
	for _, row := range rows {
		if row.site {
			lines[line{row.uri, row.span.Start.Line}] = true
		}
	}
	return fmt.Sprintf("INCOMING CALLS (%d)", len(lines))
}

func (a *app) askCallHierarchy(d *editor, outgoing bool) {
	a.askCallHierarchyAt(d, lsp.Position(caretPosition(d)), outgoing, false)
}

func (a *app) refreshCallHierarchy() {
	if len(a.calls.rows) == 0 || a.calls.root != a.root || a.calls.source == nil {
		return
	}
	a.askCallHierarchyAt(a.calls.source, a.calls.position, a.calls.outgoing, true)
}

func (a *app) askCallHierarchyAt(d *editor, pos lsp.Position, outgoing, refresh bool) {
	s := a.lspFor(d.document, false)
	current := a.lspAsked(s, d, &a.calls.asked)
	if refresh {
		n, root, version, language := a.calls.asked, a.root, d.buf.Version(), languageOf(d.document)
		current = func() bool {
			return a.calls.asked == n && a.root == root && d.buf.Version() == version &&
				languageOf(d.document) == language && a.calls.source == d && a.calls.position == pos &&
				a.calls.outgoing == outgoing && (s == nil || s.current())
		}
	} else {
		a.calls.rows = nil
	}
	if s == nil {
		a.tell(note{message: "No language server available for call hierarchy"})
		return
	}
	uri, root := serverURI(d.path), a.root
	roots := append([]string{root}, a.window.AdditionalRoots...)
	lang, text := languageOf(d.document), d.buf.String()
	openGoSources := make(map[string]string)
	openGoVersions := make(map[*document]uint64)
	if outgoing && lang == "go" {
		for _, doc := range a.docs {
			if doc.path == "" || doc.unread() || languageOf(doc) != "go" || doc.buf.Snapshot().Len() > goFieldSourceLimit {
				continue
			}
			if source := doc.buf.String(); len(source) <= goFieldSourceLimit {
				openGoSources[doc.path] = source
				openGoVersions[doc] = doc.buf.Version()
			}
		}
	}
	bg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c := s.wait(5 * time.Second)
		if c == nil {
			a.post(func() {
				if current() {
					a.lspFailed(s)
				}
			})
			return
		}
		if !c.CallHierarchy() {
			a.post(func() {
				if current() {
					a.tell(note{message: "Call hierarchy is not supported by this language server"})
				}
			})
			return
		}
		c.Open(uri, lang, text)
		items, err := c.PrepareCallHierarchy(ctx, uri, pos)
		var rows []callRow
		for _, item := range items {
			if err != nil {
				break
			}
			if outgoing {
				var calls []lsp.OutgoingCall
				calls, err = c.OutgoingCalls(ctx, item)
				for _, call := range calls {
					rows = appendOutgoingCallRow(rows, roots, call.To, item.URI, call.FromRanges)
				}
			} else {
				var calls []lsp.IncomingCall
				calls, err = c.IncomingCalls(ctx, item)
				for _, call := range calls {
					rows = appendCallRows(rows, root, call.From, call.From.URI, call.FromRanges)
				}
			}
		}
		var fieldRows []callRow
		if err == nil && outgoing && lang == "go" && c.Definition() {
			fieldRows = goFuncFieldCalls(ctx, c, roots, uri, text, pos, func(path string) (string, error) {
				if source, ok := openGoSources[path]; ok {
					return source, nil
				}
				data, err := vfs.ReadFileLimit(path, goFieldSourceLimit)
				return string(data), err
			})
		}
		a.post(func() {
			for doc, version := range openGoVersions {
				if doc.buf.Version() != version {
					fieldRows = nil
					break
				}
			}
			rows = mergeGoFieldCalls(rows, fieldRows)
			if !current() {
				return
			}
			if err != nil {
				if s.state() != lspRunning {
					a.lspFailed(s)
				} else {
					a.tell(note{message: "Call hierarchy request failed: " + err.Error()})
				}
				return
			}
			if len(rows) == 0 {
				a.calls.rows = nil
				a.tell(note{message: "No calls found"})
				return
			}
			title := "Outgoing Calls"
			if !outgoing {
				title = incomingCallTitle(rows)
			}
			a.calls.title, a.calls.root, a.calls.rows = title, root, rows
			a.calls.source, a.calls.position, a.calls.outgoing = d, pos, outgoing
			if !refresh {
				a.calls.closed = false
			}
			a.calls.incoming = !outgoing
			a.calls.list, a.calls.row = ui.OutlineState[int]{Indent: treeStep}, -1
			for i, row := range rows {
				if len(row.children) > 0 {
					a.calls.list.Open.Add(i)
				}
			}
			a.window.SidebarClosed, a.window.SidebarView = false, ""
		})
	})
}

func (a *app) sidebarCalls(c *ui.Context) {
	p := a.pal
	title := p.title(a.calls.title)
	if a.calls.incoming {
		title = a.calls.title
	}
	ui.Row(c).Height(24).Padding(0, 6, 0, 0).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.border).Children(func() {
		head := ui.ButtonBase(c.Key("calls-header")).Grow(1).Height(24).Padding(0, 0, 0, 16).Gap(2).
			AlignItems(ui.Center).Label(title)
		if head.Clicked() {
			a.calls.closed = !a.calls.closed
		}
		head.Children(func() {
			icon := iconChevronDown
			if a.calls.closed {
				icon = iconChevronRight
			}
			ui.Icon(c, icon).FontSize(12).TextColor(p.muted)
			size, spacing := p.titleLook(11, 0.4)
			ui.Text(c, title).Font(a.font.family).FontSize(size).FontWeight(700).LetterSpacing(spacing).
				TextColor(p.text).SingleLine().Grow(1)
		})
		if a.iconButton(c.Key("calls-refresh"), iconRefresh, "Refresh call hierarchy", false).Clicked() {
			a.refreshCallHierarchy()
		}
		if a.iconButton(c.Key("calls-close"), iconX, "Close call hierarchy", false).Clicked() {
			a.calls.asked++
			a.calls.rows = nil
		}
	})
	if a.calls.closed {
		return
	}
	rows := a.calls.rows
	if len(rows) == 0 || a.calls.root != a.root {
		return
	}
	var roots []int
	for i, row := range rows {
		if !row.site {
			roots = append(roots, i)
		}
	}
	clicked := -1
	base := c.Theme()
	quiet := *base
	quiet.Accent, quiet.AccentText, quiet.SurfaceHover = p.active, p.text, p.hover
	quiet.Radius = 0
	c.SetTheme(&quiet)
	a.calls.list.List.Selected = &a.calls.row
	out := ui.Outline(c.Key("call-hierarchy"), &a.calls.list, roots, func(i int) []int { return rows[i].children }, func(i int) {
		row := ui.Row(c).Grow(1).Gap(6).AlignItems(ui.Center).Height(explorerSelectionRowH).Label(rows[i].label)
		if row.Clicked() {
			clicked = i
		}
		row.Children(func() {
			icon, color := a.symbolIcon("function")
			if rows[i].site {
				icon, color = iconHash, p.muted
			}
			ui.Icon(c, icon).FontSize(14).TextColor(color)
			ui.Text(c, rows[i].label).Font(monoFallback(a.settings.FontFamily)).FontSize(a.settings.FontSize).
				FixedLineHeight(explorerSelectionRowH).SingleLine().Shrink(1).TextColor(p.text)
		})
	}).Height(0).Grow(1).MinHeight(0).Padding(0, 0, 8, 0).Gap(0)
	c.SetTheme(base)
	if clicked < 0 && (out.Changed() || out.Submitted()) && a.calls.row >= 0 && a.calls.row < a.calls.list.Rows() {
		clicked = a.calls.list.Item(a.calls.row)
	}
	if clicked >= 0 && clicked < len(rows) {
		a.focus = paneNone
		a.calls.list.List.Focus(c)
		row := rows[clicked]
		path := serverPath(a.calls.root, row.uri)
		if path == "" {
			return
		}
		from := a.navHere()
		a.openText(func() { a.openPath(path, false) })
		if ed := a.activeEditor(); ed != nil && sameDocumentPath(ed.path, path) {
			if from != nil {
				a.navPush(from)
			}
			ed.whenRead(func(ed *editor) {
				at := posRune(ed.buf.Snapshot(), fromLSP(row.span.Start))
				ed.selectRange(at, at, true)
				ed.lightLanding()
			})
		}
	}
}
