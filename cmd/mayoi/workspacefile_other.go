//go:build !windows

package main

import "os"

func replaceWorkspaceFile(from, to string) error {
	return os.Rename(from, to)
}
