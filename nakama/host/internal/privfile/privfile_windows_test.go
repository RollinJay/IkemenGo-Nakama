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
		{"not protected", fmt.Sprintf("D:(A;;FA;;;%s)", me), true, false},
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
			err := Verify(p)
			if tc.bad != (err != nil) {
				t.Fatalf("Verify = %v, want bad=%v", err, tc.bad)
			}
			if tc.bad && !errors.Is(err, ErrUnsafe) {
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
