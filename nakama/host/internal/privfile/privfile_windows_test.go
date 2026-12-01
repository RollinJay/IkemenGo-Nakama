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
	}{
		{"private", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;SY)(A;;FR;;;BA)", me), false},
		{"users read", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;BU)", me), true},
		{"authenticated users", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FA;;;AU)", me), true},
		{"everyone", fmt.Sprintf("D:P(A;;FA;;;%s)(A;;FR;;;WD)", me), true},
		{"not protected", fmt.Sprintf("D:(A;;FA;;;%s)", me), true},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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
