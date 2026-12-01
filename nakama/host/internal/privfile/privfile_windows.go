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
	user, err := userSID()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return unsafeErr(path, err.Error())
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return unsafeErr(path, "access list inherits from its parent folder")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return unsafeErr(path, "no access list (everyone has access)")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return unsafeErr(path, err.Error())
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
				sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
				continue
			}
			return unsafeErr(path, "grants access to "+sid.String())
		default:
			return unsafeErr(path, fmt.Sprintf("unexpected access entry type %d", ace.Header.AceType))
		}
	}
	return nil
}

func verifyOpen(f *os.File) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return unsafeErr(f.Name(), "cannot read its access list: "+err.Error())
	}
	return verifySD(f.Name(), sd)
}

func syncDir(string) {}
