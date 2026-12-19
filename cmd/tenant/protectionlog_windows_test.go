package main

import (
	"fmt"
	"testing"

	"golang.org/x/sys/windows"
)

func denyWrites(t *testing.T, dir string) {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := u.User.Sid.String()
	set := func(sddl string) error {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			return err
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			return err
		}
		return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	}
	if err := set(fmt.Sprintf("D:(D;OICI;0x116;;;%s)(A;OICI;FA;;;%s)", sid, sid)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := set(fmt.Sprintf("D:(A;OICI;FA;;;%s)", sid)); err != nil {
			t.Error(err)
		}
	})
}
