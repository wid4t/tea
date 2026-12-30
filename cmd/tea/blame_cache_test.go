package main

import (
	"strings"
	"testing"
	"time"

	"tea/internal/bg"
	"tea/internal/git"
)

func TestBlameCacheReuseAndInvalidation(t *testing.T) {
	hs := newHarness(t, true)
	hs.gitRepo()
	a := hs.a
	a.openFile(hs.path("README.md"), true)
	hs.settleGit()
	d := a.activeEditor()
	ctx := a.repositoryForPath(d.path)
	if ctx.git.repo == nil || ctx.git.status == nil {
		t.Fatal("repository status not available")
	}
	version := d.buf.Snapshot().Version()
	key := blameKey{repo: ctx.git.repo, path: d.path, head: ctx.git.status.Head, version: version}
	d.blame = blameState{
		valid: true, key: key, phase: blameRead,
		lines: []git.Blame{
			{Commit: "first", Author: "one", Summary: "first", Time: time.Now()},
			{Commit: "second", Author: "two", Summary: "second", Time: time.Now()},
		},
	}
	if got := a.blameLine(d, 1, version, true); !strings.HasPrefix(got, "two, ") || !strings.HasSuffix(got, " · second") {
		t.Fatalf("moving line did not reuse cache: %q", got)
	}
	if d.blame.phase != blameRead || d.blame.running || d.blame.key != key {
		t.Fatalf("moving line invalidated cache: %+v", d.blame)
	}

	d.edit(d.sel, textEdit{0, 0, "new\n"})
	newVersion := d.buf.Snapshot().Version()
	if newVersion == version {
		t.Fatal("edit did not change buffer version")
	}
	if got := a.blameLine(d, 0, newVersion, true); got != "" || d.blame.phase != blameResting || len(d.blame.lines) != 0 || d.blame.key.version != newVersion {
		t.Fatalf("buffer edit did not invalidate cache: %q, %+v", got, d.blame)
	}

	d.blame.phase = blameRead
	d.blame.lines = []git.Blame{{Commit: "old"}}
	ctx.git.status.Head += "-changed"
	if got := a.blameLine(d, 0, newVersion, true); got != "" || d.blame.phase != blameResting || len(d.blame.lines) != 0 || d.blame.key.head != ctx.git.status.Head {
		t.Fatalf("HEAD change did not invalidate cache: %q, %+v", got, d.blame)
	}
}

func TestBlameCacheRejectsStaleAsyncResult(t *testing.T) {
	for _, change := range []string{"buffer", "head"} {
		t.Run(change, func(t *testing.T) {
			hs := newHarness(t, true)
			hs.gitRepo()
			a := hs.a
			a.openFile(hs.path("README.md"), true)
			hs.settleGit()
			d := a.activeEditor()
			ctx := a.repositoryForPath(d.path)
			if ctx.git.repo == nil || ctx.git.status == nil {
				t.Fatal("repository status not available")
			}
			version := d.buf.Snapshot().Version()
			d.blame = blameState{
				valid: true, phase: blameResting, since: time.Now().Add(-2 * blamePause),
				key: blameKey{repo: ctx.git.repo, path: d.path, head: ctx.git.status.Head, version: version},
			}
			a.blameLine(d, 0, version, true)
			if !d.blame.running {
				t.Fatal("blame request did not start")
			}
			if change == "buffer" {
				d.edit(d.sel, textEdit{0, 0, "new\n"})
				if d.buf.Snapshot().Version() == version {
					t.Fatal("edit did not change buffer version")
				}
			} else {
				ctx.git.status.Head += "-changed"
			}
			deadline := time.Now().Add(settleTimeout)
			for bg.Running() != 0 {
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for background work")
				}
				time.Sleep(time.Millisecond)
			}
			a.drain()
			if d.blame.running || d.blame.valid || d.blame.phase == blameRead || len(d.blame.lines) != 0 {
				t.Fatalf("stale result accepted: %+v", d.blame)
			}
		})
	}
}
