package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"tea/internal/lsp"
	"tea/internal/remote"
)

// renameSymbol keeps the request and its snapshots until the user confirms.
type renameSymbol struct {
	ed                              *editor
	server                          *lspServer
	client                          *lsp.Client
	root, path, language, name, err string
	pos                             lsp.Position
	version                         uint64
	busy, ready                     bool
	cancel                          context.CancelFunc
	generation                      int
	targets                         []renameTarget
	count                           int
	applied                         []renameApplied
}

type renameApplied struct {
	doc        *document
	path, text string
	version    uint64
}

type renameTarget struct {
	ed                        *editor
	path, uri, language, text string
	snap                      ui.TextSnapshot
	serverVersion             int
	serverSerial              uint64
	synchronized              bool
	staged                    *document
	disk                      []byte
	edits                     []textEdit
}

func (a *app) openRenameSymbol(d *editor) {
	a.closeRenameSymbol()
	if d == nil || d.locked() || d.path == "" {
		return
	}
	s := a.lspFor(d.document, false)
	if s == nil {
		a.fail("Rename: no language server")
		return
	}
	snap := d.buf.Snapshot()
	at := min(max(d.sel[1], 0), snap.Len())
	start, end := at, at
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	for start > 0 && word([]rune(snap.Slice(start-1, start))[0]) {
		start--
	}
	for end < snap.Len() && word([]rune(snap.Slice(end, end+1))[0]) {
		end++
	}
	a.renameSymbol = &renameSymbol{ed: d, server: s, root: a.root, path: d.path,
		language: languageOf(d.document), name: snap.Slice(start, end),
		pos: lsp.Position(positionOf(snap, at)), version: snap.Version()}
	a.invalidate()
}

func (a *app) closeRenameSymbol() {
	if r := a.renameSymbol; r != nil {
		if r.cancel != nil {
			r.cancel()
		}
		r.ed.focusNext = true
		a.renameSymbol = nil
		a.invalidate()
	}
}

// renameSnapshots captures the open buffers synchronized with the server.
func (a *app) renameSnapshots(r *renameSymbol) ([]renameTarget, error) {
	var targets []renameTarget
	seen := make(map[string]*document)
	for _, doc := range a.docs {
		ed := a.docEditor(doc)
		if ed == nil || ed.path == "" || !remote.Contains(r.root, ed.path) || a.lspFor(ed.document, false) != r.server {
			continue
		}
		uri := serverURI(ed.path)
		if prior, ok := seen[uri]; ok {
			if prior != ed.document {
				return nil, fmt.Errorf("multiple buffers for %s", ed.path)
			}
			continue
		}
		if ed.locked() {
			return nil, fmt.Errorf("file is not editable: %s", ed.path)
		}
		seen[uri] = ed.document
		snap := ed.buf.Snapshot()
		targets = append(targets, renameTarget{ed: ed, path: ed.path, uri: uri,
			language: languageOf(ed.document), text: snap.String(), snap: snap})
	}
	if seen[serverURI(r.path)] != r.ed.document {
		return nil, fmt.Errorf("source editor is no longer open")
	}
	return targets, nil
}

func (a *app) renameCurrent(r *renameSymbol, targets []renameTarget) bool {
	client := r.server.live()
	if a.renameSymbol != r || a.root != r.root || a.activeEditor() != r.ed || r.ed.path != r.path ||
		r.ed.buf.Version() != r.version || languageOf(r.ed.document) != r.language || !r.server.current() || client == nil ||
		r.client != nil && r.client != client {
		return false
	}
	var stagedFiles []os.FileInfo
	for _, t := range targets {
		if t.staged != nil {
			if a.docIndex(t.path) >= 0 || !renameDiskCurrent(r.root, t) {
				return false
			}
			info, err := os.Stat(t.path)
			if err != nil {
				return false
			}
			for _, other := range stagedFiles {
				if os.SameFile(info, other) {
					return false
				}
			}
			stagedFiles = append(stagedFiles, info)
			for _, doc := range a.docs {
				if doc.path == "" || remote.Is(doc.path) {
					continue
				}
				if other, err := os.Stat(doc.path); err == nil && os.SameFile(info, other) {
					return false
				}
			}
			continue
		}
		if t.ed.path != t.path || t.ed.locked() || t.ed.buf.Version() != t.snap.Version() ||
			languageOf(t.ed.document) != t.language || a.docEditor(t.ed.document) == nil ||
			t.synchronized && !client.DocumentCurrent(t.uri, t.serverSerial, t.serverVersion, t.text) {
			return false
		}
	}
	return true
}

func (a *app) previewRenameSymbol(r *renameSymbol) {
	if a.renameSymbol != r || r.busy || len(r.applied) != 0 || strings.TrimSpace(r.name) == "" {
		return
	}
	r.ready = false
	targets, err := a.renameSnapshots(r)
	if err != nil {
		r.err = err.Error()
		return
	}
	if a.activeEditor() != r.ed || r.ed.buf.Version() != r.version || a.root != r.root {
		r.err = "Document changed. Close and start rename again."
		return
	}
	r.generation++
	r.busy, r.ready, r.err = true, false, ""
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	r.cancel = cancel
	a.requestRenameSymbol(ctx, r, targets, r.generation, r.name, 0)
}

const maxRenameRetries = 2

func (a *app) requestRenameSymbol(ctx context.Context, r *renameSymbol, targets []renameTarget, gen int, name string, retries int) {
	go func() {
		c := r.server.wait(5 * time.Second)
		var edit *lsp.WorkspaceEdit
		var err error
		if c == nil {
			err = fmt.Errorf("language server unavailable")
		} else if !c.Rename() {
			err = fmt.Errorf("language server does not support rename")
		} else {
			docs := make([]lsp.RenameDocument, len(targets))
			for i, t := range targets {
				docs[i] = lsp.RenameDocument{URI: t.uri, Language: t.language, Text: t.text, Temporary: t.staged != nil}
			}
			edit, err = c.RenameSynchronized(ctx, docs, serverURI(r.path), r.pos, name)
			if err == nil {
				for i := range targets {
					targets[i].serverVersion, targets[i].serverSerial = docs[i].Version, docs[i].Serial
					targets[i].synchronized = true
				}
			}
		}
		a.post(func() {
			if a.renameSymbol != r {
				return
			}
			if r.generation != gen {
				r.busy = false
				if r.cancel != nil {
					r.cancel()
					r.cancel = nil
				}
				return
			}
			if err == nil && (r.server.live() != c || r.client != nil && r.client != c) {
				err = fmt.Errorf("language server changed")
			}
			if err == nil {
				r.client = c
			}
			if err == nil && !a.renameCurrent(r, targets) {
				err = fmt.Errorf("document or server changed; close and start rename again")
			}
			if err == nil {
				targets, err = a.stageRenameTargets(r, edit, targets)
			}
			if err == nil && renameNeedsSync(edit, targets) {
				if retries < maxRenameRetries {
					a.requestRenameSymbol(ctx, r, targets, gen, name, retries+1)
					return
				}
				err = fmt.Errorf("rename returned new versioned targets after %d retries", maxRenameRetries)
			}
			if err == nil && !a.renameCurrent(r, targets) {
				err = fmt.Errorf("document or server changed; close and start rename again")
			}
			if err == nil {
				targets, r.count, err = validateRenameEdit(edit, targets)
			}
			r.busy = false
			if r.cancel != nil {
				r.cancel()
				r.cancel = nil
			}
			if err != nil {
				r.err = err.Error()
			} else {
				r.targets, r.ready = targets, true
			}
			a.invalidate()
		})
	}()
}

func renameNeedsSync(edit *lsp.WorkspaceEdit, targets []renameTarget) bool {
	if edit == nil {
		return false
	}
	for _, change := range edit.DocumentChanges {
		if change.TextDocument == nil || change.TextDocument.Version == nil {
			continue
		}
		for _, t := range targets {
			if t.uri == change.TextDocument.URI && t.staged != nil && !t.synchronized {
				return true
			}
		}
	}
	return false
}

// renameLocalPath accepts only canonical local file URIs inside the workspace,
// including after resolving symbolic links.
func renameLocalPath(root, uri string) (string, error) {
	if remote.Is(root) {
		return "", fmt.Errorf("closed remote rename targets are not supported")
	}
	path := serverPath(root, uri)
	if path == "" || !filepath.IsAbs(path) || serverURI(path) != uri || !remote.Contains(filepath.Clean(root), filepath.Clean(path)) {
		return "", fmt.Errorf("invalid rename target: %s", uri)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !remote.Contains(filepath.Clean(realRoot), filepath.Clean(realPath)) {
		return "", fmt.Errorf("rename target outside workspace: %s", path)
	}
	if !sameDocumentPath(realPath, path) {
		return "", fmt.Errorf("rename target uses a symbolic link: %s", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("rename target is not a regular file: %s", path)
	}
	if info.Size() > maxOpenBytes {
		return "", fmt.Errorf("rename target is too large: %s", path)
	}
	return path, nil
}

func renameDiskCurrent(root string, t renameTarget) bool {
	path, err := renameLocalPath(root, t.uri)
	if err != nil || path != t.path {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && bytes.Equal(data, t.disk)
}

// stageRenameTargets reads unopened targets without registering or editing them.
func (a *app) stageRenameTargets(r *renameSymbol, edit *lsp.WorkspaceEdit, targets []renameTarget) ([]renameTarget, error) {
	if edit == nil {
		return targets, nil
	}
	known := make(map[string]bool, len(targets))
	for _, t := range targets {
		known[t.uri] = true
	}
	stage := func(uri string) error {
		if known[uri] {
			return nil
		}
		path, err := renameLocalPath(r.root, uri)
		if err != nil {
			return err
		}
		if a.docIndex(path) >= 0 {
			return fmt.Errorf("target has an inaccessible or unsynchronized buffer: %s", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		for _, doc := range a.docs {
			if doc.path == "" || remote.Is(doc.path) {
				continue
			}
			if other, err := os.Stat(doc.path); err == nil && os.SameFile(info, other) {
				return fmt.Errorf("target aliases an open buffer: %s", path)
			}
		}
		for _, target := range targets {
			if target.staged != nil {
				if other, err := os.Stat(target.path); err == nil && os.SameFile(info, other) {
					return fmt.Errorf("duplicate rename target: %s", path)
				}
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		doc, err := readDocument(0, path, a.invalidate)
		if err != nil {
			return err
		}
		snap := doc.buf.Snapshot()
		t := renameTarget{path: path, uri: uri, language: languageOf(doc), text: snap.String(), staged: doc, disk: data, snap: snap}
		if !renameDiskCurrent(r.root, t) {
			return fmt.Errorf("rename target changed while reading: %s", path)
		}
		known[uri] = true
		targets = append(targets, t)
		return nil
	}
	for uri := range edit.Changes {
		if err := stage(uri); err != nil {
			return nil, err
		}
	}
	for _, change := range edit.DocumentChanges {
		if change.TextDocument != nil {
			if err := stage(change.TextDocument.URI); err != nil {
				return nil, err
			}
		}
	}
	return targets, nil
}

// validateRenameEdit validates every target before exposing a confirmation.
func validateRenameEdit(edit *lsp.WorkspaceEdit, targets []renameTarget) ([]renameTarget, int, error) {
	if edit == nil {
		return nil, 0, fmt.Errorf("language server returned no rename edits")
	}
	if len(edit.ChangeAnnotations) != 0 || len(edit.Changes) > 0 && len(edit.DocumentChanges) > 0 {
		return nil, 0, fmt.Errorf("annotated or mixed workspace edits are not supported")
	}
	byURI := make(map[string]int, len(targets))
	for i, t := range targets {
		byURI[t.uri] = i
	}
	seen := make(map[string]bool)
	count := 0
	add := func(uri string, version *int, edits []lsp.TextEdit) error {
		i, ok := byURI[uri]
		if !ok {
			return fmt.Errorf("open the target file before renaming: %s", uri)
		}
		if seen[uri] {
			return fmt.Errorf("duplicate workspace edit target: %s", uri)
		}
		seen[uri] = true
		t := &targets[i]
		if version != nil && (t.staged != nil && !t.synchronized || *version != t.serverVersion) {
			return fmt.Errorf("outdated document version: %s", t.path)
		}
		if err := validateSourceEdits(t.snap, edits); err != nil {
			return fmt.Errorf("invalid edits for %s: %w", t.path, err)
		}
		starts := make(map[int]bool)
		for _, e := range edits {
			if e.AnnotationID != "" {
				return fmt.Errorf("annotated edits are not supported")
			}
			start, end := posRune(t.snap, fromLSP(e.Range.Start)), posRune(t.snap, fromLSP(e.Range.End))
			if starts[start] {
				return fmt.Errorf("ambiguous edits for %s", t.path)
			}
			starts[start] = true
			t.edits = append(t.edits, textEdit{start, end, e.NewText})
			count++
		}
		return nil
	}
	for uri, edits := range edit.Changes {
		if err := add(uri, nil, edits); err != nil {
			return nil, 0, err
		}
	}
	for _, change := range edit.DocumentChanges {
		if change.Kind != "" || change.TextDocument == nil || change.AnnotationID != "" || change.URI != "" || change.OldURI != "" || change.NewURI != "" || len(change.Options) != 0 {
			return nil, 0, fmt.Errorf("file operations or annotated changes are not supported")
		}
		if err := add(change.TextDocument.URI, change.TextDocument.Version, change.Edits); err != nil {
			return nil, 0, err
		}
	}
	if count == 0 {
		return nil, 0, fmt.Errorf("language server returned no rename edits")
	}
	return targets, count, nil
}

func (a *app) applyRenameSymbol(r *renameSymbol) {
	if a.renameSymbol != r || !r.ready || len(r.applied) != 0 {
		return
	}
	a.queueEdit(r.ed, func(_ *editor) {
		if a.renameSymbol != r || !r.ready || len(r.applied) != 0 || !a.renameCurrent(r, r.targets) {
			r.ready, r.err = false, "Document or server changed. Close and start rename again."
			return
		}
		if a.editorColumn(r.ed) == nil {
			r.ready, r.err = false, "Source editor is no longer open."
			return
		}
		for _, t := range r.targets {
			if len(t.edits) == 0 {
				continue
			}
			if t.staged != nil {
				continue
			}
			for _, view := range t.ed.document.views {
				if len(view.cmds) != 0 || view.composing || view.areaInput {
					r.ready, r.err = false, "An editor has pending input. Preview again."
					return
				}
			}
		}
		for i := range r.targets {
			t := &r.targets[i]
			if len(t.edits) == 0 {
				continue
			}
			if t.staged != nil {
				a.nextID++
				t.staged.id = a.nextID
				a.docs = append(a.docs, t.staged)
				col := a.editorColumn(r.ed)
				t.ed = newEditor(t.staged)
				a.addTab(col, len(col.tabs), &colTab{ed: t.ed})
				if a.tree != nil {
					a.tree.Watch(t.path)
				}
			}
			ed := a.docEditor(t.ed.document)
			ed.endSnippet()
			sortEdits(t.edits)
			move := movedByEdits(t.edits)
			ed.hist.group = groupNone
			ed.edit([2]int{move(ed.sel[0]), move(ed.sel[1])}, t.edits...)
			r.applied = append(r.applied, renameApplied{doc: ed.document, path: t.path, text: t.text, version: ed.buf.Version()})
		}
		r.ready, r.err = false, ""
		a.invalidate()
	})
}

// renameResetCurrent checks every target before any reset edit is made.
func (a *app) renameResetCurrent(r *renameSymbol) bool {
	if a.renameSymbol != r || a.root != r.root || len(r.applied) == 0 {
		return false
	}
	for _, target := range r.applied {
		ed := a.docEditor(target.doc)
		if ed == nil || ed.path != target.path || ed.locked() || ed.buf.Version() != target.version {
			return false
		}
		for _, view := range target.doc.views {
			if len(view.cmds) != 0 || view.composing || view.areaInput {
				return false
			}
		}
	}
	return true
}

func (a *app) resetRenameSymbol(r *renameSymbol) {
	if a.renameSymbol != r || len(r.applied) == 0 {
		return
	}
	a.queueEdit(r.ed, func(_ *editor) {
		if !a.renameResetCurrent(r) {
			r.err = "A rename target changed or has pending input. Reset was not applied."
			return
		}
		for _, target := range r.applied {
			ed := a.docEditor(target.doc)
			ed.endSnippet()
			ed.hist.group = groupNone
			ed.edit(ed.sel, textEdit{0, ed.buf.Snapshot().Len(), target.text})
		}
		r.applied = nil
		r.ready = false
		r.err = ""
		r.version = r.ed.buf.Version()
		a.invalidate()
	})
}

func (a *app) renameSymbolView(c *ui.Context, d *editor) {
	r := a.renameSymbol
	if r == nil || r.ed != d {
		return
	}
	view := d.hscroll.Bounds(c)
	if view.W <= 0 || view.H <= 0 {
		return
	}
	snap := d.buf.Snapshot()
	line := min(max(r.pos.Line, 0), snap.LineCount()-1)
	g := a.geometry(d, snap.LineCount())
	width := min(float32(460), max(float32(180), view.W-d.gutterW-16))
	y := max(float32(0), min(view.H-100, editorPadY+g.top(line)-d.vscroll.Y-100))
	box := ui.Column(c.Key("rename-symbol")).Absolute().Top(y).Left(min(d.gutterW, max(float32(0), view.W-width))).Width(width).
		Padding(8).Gap(6).Background(a.pal.editor).Border(1, a.pal.border).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			in := a.textKeys(ui.TextInput(c.Key("rename-symbol-input"), &r.name)).Grow(1).MinWidth(0).
				FontSize(13).Label("New symbol name").AutoFocus()
			if in.Changed() {
				r.ready = false
				r.err = ""
				r.generation++
				if r.cancel != nil {
					r.cancel()
				}
			}
			if in.Submitted() && !r.busy {
				if r.ready {
					a.applyRenameSymbol(r)
				} else {
					a.previewRenameSymbol(r)
				}
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, "Preview").Disabled(r.busy || len(r.applied) != 0 || strings.TrimSpace(r.name) == "").Clicked() {
				a.previewRenameSymbol(r)
			}
			if ui.PrimaryButton(c, "Apply").Disabled(r.busy || !r.ready || len(r.applied) != 0).Clicked() {
				a.applyRenameSymbol(r)
			}
			if ui.Button(c, "Reset").Disabled(r.busy || len(r.applied) == 0).Clicked() {
				a.resetRenameSymbol(r)
			}
			if ui.Button(c, "Close").Clicked() {
				a.closeRenameSymbol()
			}
		})
		if r.busy {
			ui.Text(c, "Preparing rename…").FontSize(12).TextColor(a.pal.muted)
		}
		if r.err != "" {
			ui.Text(c, r.err).FontSize(12).TextColor(a.pal.dangerFg)
		}
		if r.ready || len(r.applied) != 0 {
			ui.Text(c, fmt.Sprintf("%d changes", r.count)).FontSize(12).TextColor(a.pal.text)
		}
	})
	if box.OverlayShortcut(0, ui.KeyEscape) || box.Shortcut(0, ui.KeyEscape) {
		a.closeRenameSymbol()
	}
}
