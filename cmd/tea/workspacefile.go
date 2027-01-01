package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"tea/internal/remote"
	"tea/internal/workspace"
)

type workspaceFile struct {
	Version int               `json:"version"`
	Folders []workspaceFolder `json:"folders"`
}

type workspaceFolder struct {
	Path string `json:"path"`
}

func readWorkspace(path string) ([]string, error) {
	if remote.Is(path) {
		return nil, fmt.Errorf("remote workspace files are not supported")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file workspaceFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("workspace file must contain one JSON object")
	}
	if file.Version != 1 || len(file.Folders) == 0 {
		return nil, fmt.Errorf("unsupported version or empty folders")
	}
	roots := make([]string, 0, len(file.Folders))
	canonical := make([]string, 0, len(file.Folders))
	for _, folder := range file.Folders {
		if folder.Path == "" || remote.Is(folder.Path) {
			return nil, fmt.Errorf("invalid or remote folder %q", folder.Path)
		}
		dir := folder.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(filepath.Dir(path), dir)
		}
		dir, err = filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(dir)
		if err != nil {
			return nil, fmt.Errorf("folder %q: %w", dir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("folder %q is not a directory", dir)
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, fmt.Errorf("folder %q: %w", dir, err)
		}
		for i, other := range canonical {
			if localPathContains(other, resolved) || localPathContains(resolved, other) ||
				localPathContains(roots[i], dir) || localPathContains(dir, roots[i]) {
				return nil, fmt.Errorf("folder %q overlaps %q", dir, roots[i])
			}
		}
		roots = append(roots, dir)
		canonical = append(canonical, resolved)
	}
	return roots, nil
}

func (a *app) chooseWorkspace() {
	root, tree := a.root, a.tree
	additional := slices.Clone(a.window.AdditionalRoots)
	a.host.choosePaths("Open Workspace", "Open", "", false, func(paths []string) {
		if len(paths) != 1 {
			if len(paths) > 1 {
				a.fail("Choose one workspace file.")
				a.invalidate()
			}
			return
		}
		if !a.workspacePickerCurrent(root, tree, additional) {
			return
		}
		roots, err := readWorkspace(paths[0])
		if err != nil {
			a.fail("Cannot open workspace: %s", err)
			a.invalidate()
			return
		}
		a.openWorkspaceRoots(roots)
	})
}

func (a *app) openWorkspaceRoots(roots []string) {
	apply := func() {
		for _, root := range slices.Clone(a.window.AdditionalRoots) {
			a.removeAdditionalRoot(root)
		}
		a.window.AdditionalRoots = slices.Clone(roots[1:])
		a.aiChatFilesRead.Invalidate()
		a.cancelStaleAIChatLoads()
		a.window.AdditionalExpanded = nil
		if a.tree != nil {
			if len(roots) > 1 {
				a.files.Open.Add(a.root)
			}
			for _, root := range roots[1:] {
				a.tree.AddRoot(root)
				a.files.Open.Add(root)
				a.tree.Load(root)
			}
		}
		a.settings.Changed()
		a.invalidate()
	}
	if a.root == roots[0] {
		apply()
		return
	}
	if a.root == "" {
		if !a.openSession(roots[0]) {
			return
		}
		apply()
		return
	}
	ses, oldRoot := a.session(), a.root
	a.closeAll(func() {
		if !a.closeAllAIChats() {
			return
		}
		a.stash(ses)
		a.restoreReview(nil)
		a.openSession(roots[0])
		apply()
		releaseServers(oldRoot)
	}, nil)
}

func (a *app) saveWorkspaceAs() {
	if a.root == "" || remote.Is(a.root) {
		a.fail("Saving workspaces requires a local project folder; remote workspaces are not supported.")
		a.invalidate()
		return
	}
	for _, root := range a.window.AdditionalRoots {
		if remote.Is(root) {
			a.fail("Saving remote workspace folders is not supported.")
			a.invalidate()
			return
		}
	}
	root, tree := a.root, a.tree
	additional := slices.Clone(a.window.AdditionalRoots)
	roots := append([]string{root}, additional...)
	a.host.saveAs("workspace.tea-workspace", func(path string) {
		if path == "" {
			return
		}
		if !a.workspacePickerCurrent(root, tree, additional) {
			return
		}
		if remote.Is(path) {
			a.fail("Saving remote workspace files is not supported.")
			a.invalidate()
			return
		}
		if !strings.HasSuffix(strings.ToLower(path), ".tea-workspace") {
			a.fail("Workspace filename must end in .tea-workspace.")
			a.invalidate()
			return
		}
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			a.fail("Cannot save workspace: %s", err)
			a.invalidate()
			return
		}
		save := func(replace bool) {
			if !a.workspacePickerCurrent(root, tree, additional) {
				return
			}
			if replace {
				current, err := os.Lstat(path)
				if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
					a.fail("Cannot save workspace: destination changed since confirmation.")
					a.invalidate()
					return
				}
			}
			if err := writeWorkspaceFile(path, roots, replace); err != nil {
				a.fail("Cannot save workspace: %s", err)
				a.invalidate()
			}
		}
		if info == nil {
			save(false)
			return
		}
		if !info.Mode().IsRegular() {
			a.fail("Cannot save workspace: destination is not a regular file.")
			a.invalidate()
			return
		}
		a.ask(&confirm{
			title: "Replace existing workspace file?", message: path,
			ok: "Replace", danger: true, run: func() { save(true) },
		})
	})
}

func (a *app) workspacePickerCurrent(root string, tree *workspace.Tree, additional []string) bool {
	if a.root == root && a.tree == tree && slices.Equal(a.window.AdditionalRoots, additional) {
		return true
	}
	a.fail("Workspace changed while the dialog was open; operation cancelled.")
	a.invalidate()
	return false
}

func writeWorkspace(path string, roots []string) error {
	return writeWorkspaceFile(path, roots, true)
}

func writeWorkspaceFile(path string, roots []string, replace bool) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	file := workspaceFile{Version: 1}
	for _, root := range roots {
		if remote.Is(root) {
			return fmt.Errorf("remote folders are not supported")
		}
		root, err = filepath.Abs(root)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(filepath.Dir(path), root); err == nil {
			root = rel
		}
		file.Folders = append(file.Folders, workspaceFolder{Path: root})
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	f, err := os.CreateTemp(filepath.Dir(path), ".tea-workspace-*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if !replace {
		return os.Link(temp, path)
	}
	return replaceWorkspaceFile(temp, path)
}
