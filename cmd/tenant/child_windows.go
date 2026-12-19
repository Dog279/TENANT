//go:build windows

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var childElevated = func() bool { return isElevated() }

func childUnitFiles(string) []string { return nil }

func sealSystemChild(paths ...string) error {
	system, admins, err := systemAndAdmins()
	if err != nil {
		return err
	}
	var all []string
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&linkModes != 0 {
				return fmt.Errorf("%s is a link, not a file or folder Tenant made", p)
			}
			all = append(all, p)
			return err
		})
		if err != nil {
			return err
		}
	}
	slices.Reverse(all)
	for _, p := range all {
		if err := sealPath(p, system, admins); err != nil {
			return err
		}
	}
	return nil
}

const linkModes = fs.ModeSymlink | fs.ModeIrregular

func systemAndAdmins() (system, admins *windows.SID, err error) {
	if system, err = windows.CreateWellKnownSid(windows.WinLocalSystemSid); err == nil {
		admins, err = windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	}
	return system, admins, err
}

func sealPath(p string, system, admins *windows.SID) error {
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if info.IsDir() {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	var entries []windows.EXPLICIT_ACCESS
	for _, sid := range []*windows.SID{system, admins} {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.SET_ACCESS, Inheritance: inherit,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid)},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	what := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	var owner *windows.SID
	if windows.GetCurrentProcessToken().IsElevated() {
		what, owner = what|windows.OWNER_SECURITY_INFORMATION, admins
	}
	if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, what, owner, nil, acl, nil); err != nil {
		return fmt.Errorf("protect %s: %w", p, err)
	}
	return nil
}

func sealSystemParent(dir string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	system, admins, err := systemAndAdmins()
	if err != nil {
		return err
	}
	if err := checkSystemParent(dir); err != nil {
		return err
	}
	if err := sealPath(parent, system, admins); err != nil {
		return err
	}
	return checkSystemParent(dir)
}

func checkSystemParent(dir string) error {
	parent := filepath.Dir(dir)
	system, admins, err := systemAndAdmins()
	if err != nil {
		return err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	check := func(p string, mode fs.FileMode) error {
		if mode&linkModes != 0 {
			return unsafeFolderError{p + " is a link"}
		}
		sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return err
		}
		owner, _, err := sd.Owner()
		if err != nil {
			return err
		}
		if !owner.Equals(system) && !owner.Equals(admins) && !owner.Equals(me.User.Sid) {
			name := owner.String()
			if account, domain, _, err := owner.LookupAccount(""); err == nil {
				name = domain + `\` + account
			}
			return unsafeFolderError{fmt.Sprintf("%s was made by %s, not by SYSTEM, the Administrators group or you, and its maker can change what is in it", p, name)}
		}
		return nil
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return err
	}
	if err := check(parent, info.Mode()); err != nil {
		return err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := check(filepath.Join(parent, e.Name()), e.Type()); err != nil {
			return err
		}
	}
	return nil
}

func childExeSafe(exe string) error {
	for _, v := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		dir := strings.TrimRight(os.Getenv(v), `\/`)
		if dir != "" && strings.HasPrefix(strings.ToLower(exe), strings.ToLower(dir)+`\`) {
			return nil
		}
	}
	return fmt.Errorf("%s is not under %%ProgramFiles%%, and the child runs this binary as SYSTEM at every boot: anywhere else, an account that is not an administrator may be able to replace it; "+
		`install it under %%ProgramFiles%%\Tenant and run it from there`, exe)
}

func readAccountDatabase() string {
	list, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`,
		registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer list.Close()
	sids, _ := list.ReadSubKeyNames(-1)
	var b strings.Builder
	for _, sid := range sids {
		k, err := registry.OpenKey(list, sid, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		home, _, err := k.GetStringValue("ProfileImagePath")
		k.Close()
		if err != nil {
			continue
		}
		if full, err := registry.ExpandString(home); err == nil {
			home = full
		}
		b.WriteString(home + "\n")
	}
	return b.String()
}
