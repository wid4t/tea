package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"tea/internal/bg"
	"tea/internal/git"
)

// projectRepositories keeps controllers alive when another project is selected.
type projectRepositories struct {
	contexts []*gitContext
	empty    *gitContext
	scan     bg.Refresher[string]
}

func (p *projectRepositories) mayHoldWorkTree(root, path string) bool {
	if filepath.Base(path) == ".git" {
		return true
	}
	for _, ctx := range p.contexts {
		if ctx.git.repo != nil && ctx.git.repo.Contains(root) {
			return false
		}
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) || strings.Count(filepath.ToSlash(rel), "/") >= git.NestedDepth {
		return false
	}
	for _, ctx := range p.contexts {
		if r := ctx.git.repo; r != nil && r.Contains(path) && r.Root != path {
			return false
		}
	}
	return true
}

func (a *app) ensureProject(root string) *projectRepositories {
	if a.repositories.projects == nil {
		a.repositories.projects = make(map[string]*projectRepositories)
	}
	p := a.repositories.projects[root]
	if p == nil {
		p = &projectRepositories{empty: &gitContext{app: a, git: &gitState{}, scm: &scmState{}}}
		p.scan.Invalidate()
		a.repositories.projects[root] = p
	}
	return p
}

func (a *app) selectedProject() *projectRepositories {
	return a.repositories.projects[a.repositories.project]
}

func (a *app) projectRepositoryContexts() []*gitContext {
	if p := a.selectedProject(); p != nil {
		return p.contexts
	}
	a.rootRepository()
	return a.repositories.contexts
}

func (a *app) refreshProjects() {
	state := &a.repositories
	if state.projects == nil {
		state.projects = make(map[string]*projectRepositories)
	}
	for root, p := range state.projects {
		if slices.Contains(a.window.AdditionalRoots, root) {
			continue
		}
		delete(state.projects, root)
		for _, ctx := range p.contexts {
			a.retireRepository(ctx)
		}
		if state.project == root {
			state.project = ""
			state.selected = ""
			state.picker.open = false
		}
		a.ignoredRead.Invalidate()
	}
	for _, root := range a.window.AdditionalRoots {
		p := a.ensureProject(root)
		if !p.scan.Start(root) {
			continue
		}
		bg.Go(func() {
			defer recoverCrash()
			failed := func() {
				a.post(func() {
					if p.scan.Done(root) && state.projects[root] == p {
						time.AfterFunc(5*time.Second, func() {
							a.post(func() {
								if state.projects[root] == p && slices.Contains(a.window.AdditionalRoots, root) {
									p.scan.Invalidate()
									a.invalidate()
								}
							})
						})
					}
				})
			}
			var repos []*git.Repo
			if repo, err := git.Open(root); err == nil {
				repos = append(repos, repo)
			} else {
				var gitErr *git.Error
				if !errors.As(err, &gitErr) || !strings.Contains(gitErr.Stderr, "not a git repository") {
					failed()
					return
				}
				var err error
				repos, err = git.Nested(root, git.NestedDepth)
				if err != nil {
					failed()
					return
				}
			}
			seen := make(map[string]bool)
			for _, repo := range repos {
				seen[repo.Root] = true
			}
			for i := 0; i < len(repos); i++ {
				subs, err := repos[i].Submodules()
				if err != nil {
					failed()
					return
				}
				for _, sub := range subs {
					if !seen[sub.Root] {
						seen[sub.Root] = true
						repos = append(repos, sub)
					}
				}
			}
			a.post(func() {
				if !p.scan.Done(root) || state.projects[root] != p || !slices.Contains(a.window.AdditionalRoots, root) {
					return
				}
				oldRoots := repoRoots(p.contexts)
				var next []*gitContext
				for _, repo := range repos {
					var ctx *gitContext
					for _, old := range p.contexts {
						if old.git.repo != nil && old.git.repo.Root == repo.Root {
							ctx = old
							break
						}
					}
					if ctx == nil {
						ctx = a.existingRepository(repo.Root)
					}
					if ctx == nil {
						g := &gitState{repo: repo, looked: true, remotesStale: true}
						g.statusRead.Invalidate()
						ctx = &gitContext{app: a, identity: repo, git: g, scm: &scmState{}}
					}
					next = append(next, ctx)
				}
				old := p.contexts
				p.contexts = next
				for _, ctx := range old {
					if !slices.Contains(next, ctx) {
						a.retireRepository(ctx)
					}
				}
				if state.project == root && state.selected != "" && !seen[state.selected] {
					state.selected = ""
				}
				p.empty.git.looked = true
				if !slices.Equal(oldRoots, repoRoots(next)) {
					a.ignoredRead.Invalidate()
				}
			})
		})
	}
}

func (a *app) projectSelector(c *ui.Context) {
	if len(a.window.AdditionalRoots) == 0 {
		return
	}
	roots := append([]string{a.root}, a.window.AdditionalRoots...)
	labels := make([]string, len(roots))
	used := make(map[string]bool, len(roots))
	for i, root := range roots {
		name := filepath.Base(root)
		label := name
		for n := 2; used[label]; n++ {
			label = name + " (" + strconv.Itoa(n) + ")"
		}
		labels[i] = label
		used[label] = true
	}
	index := slices.Index(roots, a.repositories.project)
	if index < 0 {
		index = 0
	}
	chosen := labels[index]
	ui.Row(c.Key("scm-project-row")).Padding(4, 8).Children(func() {
		if ui.Select(c.Key("scm-project"), &chosen, labels).Label("Project").FillWidth().Changed() {
			if i := slices.Index(labels, chosen); i >= 0 {
				if i > 0 {
					a.ensureProject(roots[i])
				}
				a.repositories.project = roots[i]
				a.repositories.selected = ""
				a.invalidate()
			}
		}
	})
}
