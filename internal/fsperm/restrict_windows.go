package fsperm

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func Supported() bool { return false }

func restrict(_ string, _ os.FileMode) error { return nil }

func createAbsent(path string) error { return createByOpening(path) }

func passOn(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return nil
	}
	const inherited = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	aces := make([]*windows.ACCESS_ALLOWED_ACE, dacl.AceCount)
	for i := range aces {
		if err := windows.GetAce(dacl, uint32(i), &aces[i]); err != nil || aces[i].Header.AceFlags&inherited != 0 {
			return nil
		}
	}
	if !keepsAccessLists(path) {
		return nil
	}
	for _, ace := range aces {
		ace.Header.AceFlags = inherited
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("%s passes no permissions on to the files made in it, and that could not be changed: %w", path, err)
	}
	return nil
}

func keepsAccessLists(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	volume := make([]uint16, windows.MAX_PATH+1)
	var flags uint32
	return windows.GetVolumePathName(p, &volume[0], uint32(len(volume))) == nil &&
		windows.GetVolumeInformation(&volume[0], nil, 0, nil, nil, &flags, nil, 0) == nil &&
		flags&windows.FILE_PERSISTENT_ACLS != 0
}
