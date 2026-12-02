//go:build windows

package privfile

import (
	"fmt"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var userSID = sync.OnceValues(func() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid.Copy()
})

// privateSDDL is the protected DACL of §4.5: the user and SYSTEM full access, Administrators
// read (for backup tools), nothing inherited. Folders pass the same entries on to new children.
func privateSDDL(dir bool) (string, error) {
	sid, err := userSID()
	if err != nil {
		return "", err
	}
	inh := ""
	if dir {
		inh = "OICI"
	}
	return fmt.Sprintf("D:P(A;%[1]s;FA;;;%[2]s)(A;%[1]s;FA;;;SY)(A;%[1]s;FR;;;BA)", inh, sid.String()), nil
}

func securityAttributes(dir bool) (*windows.SecurityAttributes, error) {
	s, err := privateSDDL(dir)
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(s)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

func createPrivate(name string) (*os.File, error) {
	sa, err := securityAttributes(false)
	if err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, sa,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if err == windows.ERROR_FILE_EXISTS || err == windows.ERROR_ALREADY_EXISTS {
			return nil, os.ErrExist
		}
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

func mkdirPrivate(dir string) error {
	sa, err := securityAttributes(true)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(p, sa); err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			return os.ErrExist
		}
		return err
	}
	return nil
}

// Verify reads the DACL that took effect on path. It must be protected (no inheritance) and
// allow access only to the current user, SYSTEM and Administrators.
func Verify(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return unsafeErr(path, "is a symbolic link")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		// FAT/exFAT and some shares have no ACLs at all.
		return unsafeErr(path, "cannot read its access list: "+err.Error())
	}
	return verifySD(path, sd)
}

func verifySD(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	return verifySDOn(path, sd, UnderWine())
}

// verifySDOn is verifySD with the Wine check chosen by the caller (tests use both).
//
// Under Wine only, a DACL that is not marked protected is accepted when it still allows only
// the user, SYSTEM and Administrators: stock Wine keeps no Windows access lists at all. It turns
// the DACL a file is created with into Unix permission bits, and every later query rebuilds a
// DACL from those bits (SYSTEM and the owner from the owner bits, Everyone from the "other"
// bits), never protected and without the Administrators entry (wine-staging's stored ACLs keep
// the real DACL and pass the strict check). The rebuilt DACL still shows whether others can
// read the file, so that is what is checked. Real Windows always needs the protected flag.
func verifySDOn(path string, sd *windows.SECURITY_DESCRIPTOR, wine bool) error {
	control, _, err := sd.Control()
	if err != nil {
		return unsafeErr(path, err.Error())
	}
	relaxed := false
	if control&windows.SE_DACL_PROTECTED == 0 {
		if !wine {
			return unsafeErr(path, "access list inherits from its parent folder")
		}
		relaxed = true
	}
	ownerEntry, err := checkEntries(path, sd, false)
	if err != nil {
		return err
	}
	if relaxed {
		// Wine rebuilds the owner's entry from the owner bits; a list without it is not one
		// Wine made for a private file (and an empty or absent list proves nothing).
		if !ownerEntry {
			return unsafeErr(path, "access list is not protected and does not name its owner")
		}
		wineNotice()
	}
	return nil
}

// VerifyClosed checks a folder that holds programs, scripts or backups rather than secrets: the
// access list that took effect (inherited or not) must allow nobody but the current user,
// SYSTEM and Administrators (and CREATOR OWNER, which only passes the creator's own access on).
// Unlike Verify it does not need the protected flag, so a folder inside the user's profile,
// which inherits exactly those entries, passes, while one under C:\ that inherits access for
// Users or Authenticated Users is refused.
func VerifyClosed(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return unsafeErr(path, "is a symbolic link")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return unsafeErr(path, "cannot read its access list: "+err.Error())
	}
	_, err = checkEntries(path, sd, true)
	return err
}

// checkEntries refuses a missing DACL and any allow entry for someone other than the user,
// SYSTEM and Administrators (plus CREATOR OWNER when creatorOwner is set). It reports whether
// the user's own entry was present.
func checkEntries(path string, sd *windows.SECURITY_DESCRIPTOR, creatorOwner bool) (bool, error) {
	user, err := userSID()
	if err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return false, unsafeErr(path, "no access list (everyone has access)")
	}
	ownerEntry := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, unsafeErr(path, err.Error())
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if sid.Equals(user) {
				ownerEntry = true
				continue
			}
			if sid.IsWellKnown(windows.WinLocalSystemSid) ||
				sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
				(creatorOwner && sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
				continue
			}
			return false, unsafeErr(path, "other users on this computer can open or change it (access for "+sid.String()+")")
		default:
			return false, unsafeErr(path, fmt.Sprintf("unexpected access entry type %d", ace.Header.AceType))
		}
	}
	return ownerEntry, nil
}

// UnderWine reports whether this program runs under Wine: ntdll.dll exports wine_get_version
// (the ntdll of real Windows never does, and it is a system DLL a user cannot replace) and
// HKLM\Software\Wine exists.
var UnderWine = sync.OnceValue(func() bool {
	if windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() != nil {
		return false
	}
	var k windows.Handle
	name, err := windows.UTF16PtrFromString(`Software\Wine`)
	if err != nil {
		return false
	}
	if windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE, name, 0, windows.KEY_READ, &k) != nil {
		return false
	}
	windows.RegCloseKey(k)
	return true
})

var wineNotice = sync.OnceFunc(func() {
	Logf("privfile: running under Wine, which keeps no Windows access lists (it rebuilds them " +
		"from the Unix permission bits), so private files are not marked protected; they are " +
		"accepted because they allow only this user, SYSTEM and Administrators. Real Windows " +
		"always needs the protected flag. Under Wine the Unix group bits follow the umask: " +
		"run with umask 077 to keep the data folder closed to the Unix group too.")
})

func verifyOpen(f *os.File) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return unsafeErr(f.Name(), "cannot read its access list: "+err.Error())
	}
	return verifySD(f.Name(), sd)
}

func syncDir(string) {}
