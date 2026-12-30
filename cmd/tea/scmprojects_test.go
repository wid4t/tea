package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tea/internal/git"
)

func TestProjectRepositorySelectionKeepsContexts(t *testing.T) {
	hs := newHarness(t, false)
	a := hs.a
	other := t.TempDir()
	a.window.AdditionalRoots = []string{other}
	a.git.repo = &git.Repo{Root: a.root}
	primary := a.rootRepository()
	secondary := &gitContext{app: a, git: &gitState{repo: &git.Repo{Root: other}}, scm: &scmState{}}
	project := &projectRepositories{contexts: []*gitContext{secondary}, empty: &gitContext{app: a, git: &gitState{}, scm: &scmState{}}}
	a.repositories.projects = map[string]*projectRepositories{other: project}

	primary.git.message = "primary draft"
	secondary.git.message = "secondary draft"
	a.selectRepository(other)
	if a.selectedProject() != project || a.repository() != secondary {
		t.Fatal("selecting the additional repository did not select its project and context")
	}
	if got := a.repositoryChoices(); !slices.Equal(got, []string{"", other}) {
		t.Fatalf("additional project choices = %q", got)
	}
	if got := a.repositoryForPath(filepath.Join(other, "file.txt")); got != secondary {
		t.Fatal("additional project file resolved to the wrong Git context")
	}
	a.selectRepository(a.root)
	if a.selectedProject() != nil || a.repository() != primary {
		t.Fatal("selecting the primary repository did not return to its project")
	}
	if primary.git.message != "primary draft" || secondary.git.message != "secondary draft" {
		t.Fatal("switching projects lost or shared commit drafts")
	}
}

func TestProjectRepositoryRemovalFallsBack(t *testing.T) {
	hs := newHarness(t, false)
	a := hs.a
	other := t.TempDir()
	a.git.repo = &git.Repo{Root: a.root}
	primary := a.rootRepository()
	secondary := &gitContext{app: a, git: &gitState{repo: &git.Repo{Root: other}}, scm: &scmState{}}
	project := &projectRepositories{contexts: []*gitContext{secondary}, empty: &gitContext{app: a, git: &gitState{}, scm: &scmState{}}}
	a.window.AdditionalRoots = []string{other}
	a.repositories.projects = map[string]*projectRepositories{other: project}
	a.selectRepository(other)

	a.window.AdditionalRoots = nil
	a.refreshProjects()
	if a.selectedProject() != nil || a.repository() != primary {
		t.Fatal("removing the selected project did not fall back to the primary repository")
	}
	if secondary.git.repo != nil || a.repositories.projects[other] != nil {
		t.Fatal("removed project retained its Git context")
	}
}

func TestAdditionalProjectAutomaticRepositoryFollowsActiveFile(t *testing.T) {
	hs := newHarness(t, false)
	a := hs.a
	other := t.TempDir()
	sub := filepath.Join(other, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "file.txt")
	if err := os.WriteFile(file, []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFile(file, true)
	hs.settle()
	first := &gitContext{app: a, git: &gitState{repo: &git.Repo{Root: other}}, scm: &scmState{}}
	second := &gitContext{app: a, git: &gitState{repo: &git.Repo{Root: sub}}, scm: &scmState{}}
	a.window.AdditionalRoots = []string{other}
	a.repositories.projects = map[string]*projectRepositories{
		other: {contexts: []*gitContext{first, second}, empty: &gitContext{app: a, git: &gitState{}, scm: &scmState{}}},
	}
	a.repositories.project = other
	a.repositories.selected = ""
	if got := a.repository(); got != second {
		t.Fatal("automatic repository selection did not follow the active file in the additional project")
	}
}
