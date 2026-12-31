package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDebugSourcePaths(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "src", "main.go")
	got := debugSourcePath(root, filepath.Join("src", "..", "src", "main.go"))
	if got != want || !debugSamePath(got, want) {
		t.Fatalf("source path = %q, want %q", got, want)
	}
	if debugSourcePath(root, "") != "" || debugSamePath("", "") || debugSamePath(want, filepath.Join(root, "other.go")) {
		t.Fatal("invalid or different paths matched")
	}
	if runtime.GOOS == "windows" && !debugSamePath(want, strings.ToUpper(want)) {
		t.Fatal("Windows paths should match regardless of case")
	}
}

func TestStopDebugClearsExecutionLocation(t *testing.T) {
	a := &app{}
	a.debug.executionPath, a.debug.executionLine = "source.go", 12
	a.stopDebug()
	if a.debug.executionPath != "" || a.debug.executionLine != 0 {
		t.Fatal("stop retained execution location")
	}
}
