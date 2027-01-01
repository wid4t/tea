package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"tea/internal/symbols"
	"tea/locales"
)

// sidebarOutline lists symbols of the editor currently shown beside the Explorer.
func (a *app) sidebarOutline(c *ui.Context) {
	p := a.pal
	ui.Row(c).Height(24).Padding(0, 6, 0, 0).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.border).Children(func() {
		head := ui.ButtonBase(c.Key("outline-header")).Grow(1).Height(24).Padding(0, 0, 0, 16).Gap(2).
			AlignItems(ui.Center).Label("Outline")
		if head.Clicked() {
			a.outlineClosed = !a.outlineClosed
		}
		head.Children(func() {
			icon := iconChevronDown
			if a.outlineClosed {
				icon = iconChevronRight
			}
			ui.Icon(c, icon).FontSize(12).TextColor(p.muted)
			size, spacing := p.titleLook(11, 0.4)
			ui.Text(c, p.title("Outline")).Font(a.font.family).FontSize(size).FontWeight(700).LetterSpacing(spacing).
				TextColor(p.text).SingleLine().Grow(1)
		})
		if a.iconButton(c.Key("outline-refresh"), iconRefresh, "Refresh Outline", false).Clicked() {
			a.quick.syms.symbols = nil
			a.outlineRow = -1
		}
		if a.iconButton(c.Key("outline-close"), iconX, "Close Outline", false).Clicked() {
			a.outlineHidden = true
		}
	})
	if a.outlineClosed {
		return
	}
	d := a.activeEditor()
	if d == nil {
		a.outlineEditor, a.outlineRow = nil, -1
		ui.Text(c, locales.SymbolNoFile()).FontSize(12).TextColor(p.muted).Padding(6, 12)
		return
	}
	version, markdown := d.buf.Version(), markdownOf(d)
	if a.outlineEditor != d || a.outlineVersion != version || a.outlineMarkdown != markdown {
		a.outlineEditor, a.outlineVersion, a.outlineMarkdown = d, version, markdown
		a.outlineRow = -1
	}
	syms, _ := a.symbolsOf(d)
	if len(syms) == 0 {
		ui.Text(c, locales.SymbolsNone()).FontSize(12).TextColor(p.muted).Padding(6, 12)
		return
	}
	roots := make([]int, len(syms))
	for i := range roots {
		roots[i] = i
	}
	clicked := -1
	base := c.Theme()
	quiet := *base
	quiet.Accent, quiet.AccentText, quiet.SurfaceHover = p.active, p.text, p.hover
	quiet.Radius = 0
	c.SetTheme(&quiet)
	a.outline.List.Selected = &a.outlineRow
	out := ui.Outline(c.Key("sidebar-outline"), &a.outline, roots, func(int) []int { return nil }, func(i int) {
		sym := syms[i]
		row := ui.Row(c).Grow(1).Gap(6).AlignItems(ui.Center).Height(explorerSelectionRowH).Label(sym.Name)
		if row.Clicked() {
			clicked = i
		}
		row.ContextMenu(func(m *ui.Menu) {
			available := (sym.Kind == "function" || sym.Kind == "method") && strings.HasSuffix(d.path, ".go")
			if m.Item("Add to Chat").Disabled(!available).Chosen() {
				a.post(func() { a.addOutlineFunctionToAIChat(d, sym) })
			}
		})
		row.Children(func() {
			icon, col := a.symbolIcon(sym.Kind)
			ui.Icon(c, icon).FontSize(14).TextColor(col)
			ui.Text(c, sym.Name).Font(monoFallback(a.settings.FontFamily)).FontSize(a.settings.FontSize).FixedLineHeight(explorerSelectionRowH).SingleLine().Shrink(1).TextColor(p.text)
		})
	}).Height(0).Grow(1).MinHeight(0).Padding(0, 0, 8, 0).Gap(0)
	c.SetTheme(base)
	if clicked < 0 && (out.Changed() || out.Submitted()) {
		clicked = a.outlineRow
	}
	if clicked >= 0 && clicked < len(syms) {
		a.outlineRow = clicked
		a.focus = paneNone
		a.outline.List.Focus(c)
		a.openSymbolAt(d, syms[clicked], false)
	}
}

// addOutlineFunctionToAIChat selects the exact Go declaration in the current
// buffer, then attaches the lines it spans. Other languages need reliable ranges.
func (a *app) addOutlineFunctionToAIChat(d *editor, sym symbols.Symbol) {
	if d.path == "" || !strings.HasSuffix(d.path, ".go") {
		return
	}
	version := d.buf.Version()
	text := d.buf.String()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, d.path, text, 0)
	if err != nil {
		a.fail("Cannot add function to chat: %s", err)
		return
	}
	for _, node := range file.Decls {
		decl, ok := node.(*ast.FuncDecl)
		if !ok || decl.Name.Name != sym.Name || fset.Position(decl.Pos()).Line != sym.Line+1 {
			continue
		}
		start := fset.File(decl.Pos()).Offset(decl.Pos())
		end := fset.File(decl.End()).Offset(decl.End())
		lineStart := sym.Line + 1
		lineEnd := fset.Position(decl.End() - 1).Line
		startRune := utf8.RuneCountInString(text[:start])
		endRune := startRune + utf8.RuneCountInString(text[start:end])
		if d.preview != nil {
			a.setPreview(d, false)
		}
		a.queueEdit(d, func(d *editor) {
			if d.buf.Version() != version {
				return
			}
			d.selectRange(startRune, endRune, false)
			a.sendSelectionToAIChat(d.path, lineStart, lineEnd)
		})
		return
	}
	a.fail("Cannot add function to chat: declaration not found")
}
