//go:build windows

package main

// child_windows.go (TEN-531): what `tenant child install --system` needs
// from Windows: who is elevated, and the two things that make "runs as
// SYSTEM" safe to offer.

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

// childElevated reports whether this command has an administrator's token.
// It goes through isElevated, so a test that swaps one swaps both.
var childElevated = func() bool { return isElevated() }

// childUnitFiles: a Windows child's unit is a task or a service, registered
// with their managers. There is no file to protect.
func childUnitFiles(string) []string { return nil }

// sealSystemChild makes the files of a --system child the service account's
// alone: SYSTEM, and the Administrators group so that an elevated `tenant
// child status`, pause or uninstall still works, hold full control and
// nobody else holds anything, inherited rights included.
//
// internal/secrets already writes these files owner-only, but "owner" there
// is whoever ran the command: an administrator who installs the child is
// then named on its key by their own account, which a program of theirs
// that is not elevated also runs as. Here the administrator's own name comes
// off, and when this command is elevated the files are handed to the
// Administrators group, so that not even ownership is left with the account.
func sealSystemChild(paths ...string) error {
	system, admins, err := systemAndAdmins()
	if err != nil {
		return err
	}
	// Children before their directory: once a directory is sealed, an account
	// that is not elevated can no longer reach into it.
	var all []string
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&linkModes != 0 {
				// Its access list would be set on what it points to.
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

// linkModes are a symbolic link and, since Go 1.23, a junction (a mount point).
const linkModes = fs.ModeSymlink | fs.ModeIrregular

func systemAndAdmins() (system, admins *windows.SID, err error) {
	if system, err = windows.CreateWellKnownSid(windows.WinLocalSystemSid); err == nil {
		admins, err = windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	}
	return system, admins, err
}

// sealPath gives p alone the access list sealSystemChild describes.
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
	// Only a token that really is elevated may name the group as owner, so
	// this asks Windows and not childElevated, which a test may have swapped.
	if windows.GetCurrentProcessToken().IsElevated() {
		what, owner = what|windows.OWNER_SECURITY_INFORMATION, admins
	}
	if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, what, owner, nil, acl, nil); err != nil {
		return fmt.Errorf("protect %s: %w", p, err)
	}
	return nil
}

// sealSystemParent closes the folder that holds the child's two
// (C:\ProgramData\tenant) as sealSystemChild closes those, and checks what
// is already in it. A folder made in ProgramData lets every account create
// files and folders in it, and the account that makes a folder owns it. One
// that made this folder before the child was installed, or put something in
// it while it was open, could move the child's sealed folder aside and put
// its own child.json in its place, which the service would then follow as
// SYSTEM. So the folder and each thing in it must be a real folder or file,
// not a link, made by SYSTEM, the Administrators group or this account; the
// error names what to delete. It looks before it changes anything, and once
// more after the folder is closed, for what got in meanwhile.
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
	return checkSystemParent(dir) // anything put in it before it was closed
}

// checkSystemParent is the looking sealSystemParent does, and changes
// nothing: the folder that holds the child's two and each thing in it must
// be a real folder or file made by SYSTEM, the Administrators group or this
// account. What is not is an unsafeFolderError that names it.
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

// childExeSafe refuses a binary anywhere but under Program Files: the service
// would run whatever was put in its place, as SYSTEM, and Program Files is
// the one place Windows itself closes to accounts that are not
// administrators. A folder made elsewhere on the system drive (C:\Tenant,
// C:\tools) takes the drive's own access list, which lets every signed-in
// account change the files in it.
// ponytail: judged by where the file is. Read the access lists of the file
// and of every folder above it instead, when an install that was closed by
// hand somewhere else has to be allowed.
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

// readAccountDatabase lists the profile folder of every account that has
// one, a line each, from the registry's profile list: a profile can be on
// another drive, and the built-in service accounts keep theirs under the
// Windows folder.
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
			home = full // the value is written as %SystemRoot%\... or %SystemDrive%\...
		}
		b.WriteString(home + "\n")
	}
	return b.String()
}
