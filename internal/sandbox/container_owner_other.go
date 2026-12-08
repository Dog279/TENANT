//go:build !linux

package sandbox

import "errors"

// statFolderOwner has an answer on Linux only: elsewhere the engine is a
// virtual machine's, which shares a folder with any user, and who owns it on
// the host does not decide what a command can write.
func statFolderOwner(string) (folderOwner, error) {
	return folderOwner{}, errors.New("folder owners are read on Linux only")
}
