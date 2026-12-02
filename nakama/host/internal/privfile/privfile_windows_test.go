//go:build windows

package privfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createWithSDDL makes a file with an explicit security descriptor, bypassing privfile.
func createWithSDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	p, _ := windows.UTF16PtrFromString(path)
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(h)
}

// storedGrantsEveryone reads back path's DACL and reports whether it allows Everyone anything.
func storedGrantsEveryone(t *testing.T, path string) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return true
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && sid.IsWellKnown(windows.WinWorldSid) {
			return true
		}
	}
	return false
}

func TestVerifyRefusesWindowsDACL(t *testing.T) {
	dir := t.TempDir()
	sid, err := userSID()
	if err != nil {
		t.Fatal(err)
	}
	me := sid.String()
	tests := []struct {
		name string
		sddl string
		bad  bool
		wine bool // the case means the same under stock Wine, which keeps only Unix bits
	}{
		{"private", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)(A;;FR;;;BA)", me), false, true},
		{"users read", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;BU)", me), true, false},
		{"authenticated users", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;AU)", me), true, false},
		{"everyone", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;WD)", me), true, true},
		// An explicit DACL given to CreateFile is stored as not inheriting (real Windows reports
		// it protected), so the "not protected" case is made by unprotecting it afterwards.
		{"not protected", fmt.Sprintf("D:P(A;;FA;;;%s)", me), true, false},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if UnderWine() && !tc.wine {
				// Stock Wine drops entries for groups other than Everyone and the protected
				// flag when it stores the DACL as Unix bits; TestVerifySDWine covers the rule.
				t.Skip("under Wine this access list cannot be stored")
			}
			p := filepath.Join(dir, fmt.Sprintf("f%d", i))
			createWithSDDL(t, p, tc.sddl)
			if tc.name == "not protected" {
				unprotectDACL(t, p)
			}
			want := tc.bad
			if UnderWine() && tc.bad && !storedGrantsEveryone(t, p) {
				// Wine keeps the Everyone entry only as Unix "other" bits, and the umask
				// (077, as the Wine run uses) may remove them: then the file really is
				// private, Wine reports no Everyone entry, and Verify is right to accept it.
				want = false
			}
			err := Verify(p)
			if want != (err != nil) {
				t.Fatalf("Verify = %v, want bad=%v", err, want)
			}
			if want && !errors.Is(err, ErrUnsafe) {
				t.Fatalf("error %v does not wrap ErrUnsafe", err)
			}
		})
	}
}

func TestPrivateFolderAndFileWindows(t *testing.T) {
	d := filepath.Join(t.TempDir(), "keys")
	if err := MkdirPrivate(d); err != nil {
		t.Fatal(err)
	}
	if err := Verify(d); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, "k")
	if err := Write(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := Verify(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(p); err != nil {
		t.Fatal(err)
	}
}

// TestVerifySDWine checks the Wine-only rule on descriptors built in memory, so it means the
// same on Windows and under Wine: an unprotected DACL passes only under Wine, and only when it
// allows nobody but the user, SYSTEM and Administrators.
func TestVerifySDWine(t *testing.T) {
	sid, err := userSID()
	if err != nil {
		t.Fatal(err)
	}
	me := sid.String()
	tests := []struct {
		name                  string
		sddl                  string
		badWindows, badOnWine bool
	}{
		{"protected private", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)(A;;FR;;;BA)", me), false, false},
		// What stock Wine reports for a file created private: owner bits as SYSTEM + owner.
		{"wine rebuilt private", fmt.Sprintf("D:(A;;FA;;;SY)(A;;FA;;;%s)", me), true, false},
		{"wine rebuilt folder", fmt.Sprintf("D:(A;OICI;FA;;;SY)(A;OICI;FA;;;%s)", me), true, false},
		// Unix "other" bits come back as an Everyone entry.
		{"wine rebuilt world read", fmt.Sprintf("D:(A;;FA;;;SY)(A;;FA;;;%s)(A;;0x1200a9;;;WD)", me), true, true},
		{"unprotected users", fmt.Sprintf("D:(A;;FA;;;%s)(A;;FR;;;BU)", me), true, true},
		{"inherited everyone", fmt.Sprintf("D:(A;;FA;;;%s)(A;ID;FR;;;WD)", me), true, true},
		{"protected everyone", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;WD)", me), true, true},
		{"no dacl", "D:NO_ACCESS_CONTROL", true, true},
		{"empty dacl", "D:", true, true},
		{"system only", "D:(A;;FA;;;SY)", true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			for _, wine := range []bool{false, true} {
				want := tc.badWindows
				if wine {
					want = tc.badOnWine
				}
				err := verifySDOn("x", sd, wine)
				if want != (err != nil) {
					t.Errorf("wine=%v: verify = %v, want bad=%v", wine, err, want)
				}
				if err != nil && !errors.Is(err, ErrUnsafe) {
					t.Errorf("wine=%v: %v does not wrap ErrUnsafe", wine, err)
				}
			}
		})
	}
}

// TestCheckEntriesClosed covers VerifyClosed's rule on descriptors built in memory: inherited
// entries are fine as long as only the user, SYSTEM, Administrators and CREATOR OWNER have
// access; the entries a new folder under C:\ inherits (Users, Authenticated Users) are refused.
func TestCheckEntriesClosed(t *testing.T) {
	sid, err := userSID()
	if err != nil {
		t.Fatal(err)
	}
	me := sid.String()
	tests := []struct {
		name string
		sddl string
		bad  bool
	}{
		{"profile inherited", fmt.Sprintf("D:(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FA;;;%s)", me), false},
		{"protected private", fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FR;;;BA)", me), false},
		{"creator owner", fmt.Sprintf("D:(A;OICIIOID;GA;;;CO)(A;OICIID;FA;;;SY)(A;OICIID;FA;;;%s)", me), false},
		{"drive root users", fmt.Sprintf("D:(A;OICIID;FA;;;BA)(A;OICIID;FA;;;SY)(A;OICIID;0x1200a9;;;BU)(A;OICIID;FA;;;%s)", me), true},
		{"drive root authenticated users", fmt.Sprintf("D:(A;OICIID;FA;;;SY)(A;OICIID;0x1301bf;;;AU)(A;OICIID;FA;;;%s)", me), true},
		{"everyone", fmt.Sprintf("D:(A;OICIID;FA;;;%s)(A;OICIID;FR;;;WD)", me), true},
		{"no dacl", "D:NO_ACCESS_CONTROL", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "no dacl" && UnderWine() {
				// Wine parses NO_ACCESS_CONTROL as an empty list (no access for anyone),
				// which is closed; real Windows gives the null list this case is about.
				t.Skip("Wine turns a null DACL into an empty one")
			}
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			if err != nil {
				t.Fatal(err)
			}
			_, err = checkEntries("x", sd, true)
			if tc.bad != (err != nil) {
				t.Fatalf("checkEntries = %v, want bad=%v", err, tc.bad)
			}
			if err != nil && !errors.Is(err, ErrUnsafe) {
				t.Fatalf("%v does not wrap ErrUnsafe", err)
			}
		})
	}
	// Verify itself still refuses CREATOR OWNER on a private file's list.
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;CO)", me))
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySDOn("x", sd, false); err == nil {
		t.Fatal("Verify accepted a CREATOR OWNER entry")
	}
}

func TestVerifyClosedPrivateFolder(t *testing.T) {
	d := filepath.Join(t.TempDir(), "root")
	if err := MkdirPrivate(d); err != nil {
		t.Fatal(err)
	}
	if err := VerifyClosed(d); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(d, "bin")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := VerifyClosed(sub); err != nil {
		t.Fatalf("a folder inheriting from a private root: %v", err)
	}
}

// unprotectDACL clears the protected flag of path's DACL, as when a file inherits from its
// folder: Windows then merges the folder's inheritable entries into it.
func unprotectDACL(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}
