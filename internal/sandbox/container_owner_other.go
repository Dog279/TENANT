//go:build !linux

package sandbox

import "errors"

func statFolderOwner(string) (folderOwner, error) {
	return folderOwner{}, errors.New("folder owners are read on Linux only")
}
