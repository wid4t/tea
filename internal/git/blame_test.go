package git

import (
	"path/filepath"
	"testing"
)

func TestBlameFileMultipleLines(t *testing.T) {
	r, git := repo(t)
	path := filepath.Join(r.Root, "a.txt")
	write(t, r.Root, "a.txt", "one\nTWO\nthree\n")
	git("add", "a.txt")
	git("-c", "user.name=other", "commit", "-q", "-m", "second")

	blames, err := r.BlameFile(path, "one\nTWO\nthree\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(blames) != 3 {
		t.Fatalf("got %d blames, want 3: %+v", len(blames), blames)
	}
	first, second, third := blames[0], blames[1], blames[2]
	if first.Commit == "" || first.Author != "t" || first.Summary != "first" || first.Time.IsZero() {
		t.Errorf("first line: %+v", first)
	}
	if second.Commit == "" || second.Commit == first.Commit || second.Author != "other" || second.Summary != "second" || second.Time.IsZero() {
		t.Errorf("second line: %+v", second)
	}
	if third.Commit != first.Commit || third.Author != first.Author || third.Summary != first.Summary || !third.Time.Equal(first.Time) {
		t.Errorf("third line: %+v, want metadata from first line %+v", third, first)
	}
}

func TestBlameFileUnsavedLines(t *testing.T) {
	r, _ := repo(t)
	path := filepath.Join(r.Root, "a.txt")
	blames, err := r.BlameFile(path, "one\nTWO\nthree\nnew line\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(blames) != 4 {
		t.Fatalf("got %d blames, want 4: %+v", len(blames), blames)
	}
	for _, i := range []int{0, 2} {
		if blames[i].Commit == "" || blames[i].Author != "t" || blames[i].Summary != "first" || blames[i].Time.IsZero() {
			t.Errorf("committed line %d: %+v", i, blames[i])
		}
	}
	if blames[0].Commit != blames[2].Commit {
		t.Errorf("unchanged lines have different commits: %+v, %+v", blames[0], blames[2])
	}
	for _, i := range []int{1, 3} {
		if blames[i].Commit != "" {
			t.Errorf("uncommitted line %d: %+v", i, blames[i])
		}
	}
}
