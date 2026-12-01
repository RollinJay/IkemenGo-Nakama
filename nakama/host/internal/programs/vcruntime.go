package programs

import (
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The Microsoft Visual C++ runtime DLLs some Windows PostgreSQL builds import (§3.8 note 3).
var vcRuntimeRE = regexp.MustCompile(`(?i)^(vcruntime140(_[0-9]+)?|msvcp140(_[a-z0-9]+)?)\.dll$`)

// system32Dir is the folder Windows loads system DLLs from ("" off Windows); a variable so
// tests can leave it out.
var system32Dir = defaultSystem32Dir

// PEImports returns the DLL names in a PE file's import table. (debug/pe's ImportedLibraries
// returns nothing for PE files, so the table is read here.)
func PEImports(path string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, fmt.Errorf("programs: %s: %w", filepath.Base(path), err)
	}
	defer f.Close()
	var dd pe.DataDirectory
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		if oh.NumberOfRvaAndSizes > pe.IMAGE_DIRECTORY_ENTRY_IMPORT {
			dd = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_IMPORT]
		}
	case *pe.OptionalHeader64:
		if oh.NumberOfRvaAndSizes > pe.IMAGE_DIRECTORY_ENTRY_IMPORT {
			dd = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_IMPORT]
		}
	}
	if dd.VirtualAddress == 0 {
		return nil, nil
	}
	readAt := func(rva uint32, n int) ([]byte, error) {
		for _, s := range f.Sections {
			size := max(s.VirtualSize, s.Size)
			if rva >= s.VirtualAddress && rva-s.VirtualAddress < size {
				off := int64(rva - s.VirtualAddress)
				b := make([]byte, n)
				m, err := s.ReadAt(b, off)
				if m == 0 && err != nil {
					return nil, err
				}
				return b[:m], nil
			}
		}
		return nil, errors.New("address outside every section")
	}
	var out []string
	for i := uint32(0); i < 4096; i++ {
		desc, err := readAt(dd.VirtualAddress+i*20, 20)
		if err != nil || len(desc) < 20 {
			return out, fmt.Errorf("programs: %s: bad import table", filepath.Base(path))
		}
		if allZero(desc) {
			return out, nil
		}
		nameRVA := binary.LittleEndian.Uint32(desc[12:16])
		name, err := readAt(nameRVA, 256)
		if err != nil && err != io.EOF {
			return out, fmt.Errorf("programs: %s: bad import name", filepath.Base(path))
		}
		if j := strings.IndexByte(string(name), 0); j >= 0 {
			name = name[:j]
		}
		out = append(out, string(name))
	}
	return out, fmt.Errorf("programs: %s: import table too long", filepath.Base(path))
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// VCRuntimeImports lists (lower case, sorted) the VC++ runtime DLLs that the PostgreSQL
// executables in pgRoot/bin and the DLLs in pgRoot/bin and pgRoot/lib import.
func VCRuntimeImports(pgRoot string) ([]string, error) {
	seen := map[string]bool{}
	for _, pat := range []string{"bin/*.exe", "bin/*.dll", "lib/*.dll"} {
		files, _ := filepath.Glob(filepath.Join(pgRoot, filepath.FromSlash(pat)))
		for _, file := range files {
			dlls, err := PEImports(file)
			if err != nil {
				return nil, err
			}
			for _, d := range dlls {
				if vcRuntimeRE.MatchString(d) {
					seen[strings.ToLower(d)] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	sort.Strings(out)
	return out, nil
}

// MissingVCRuntime lists the VC++ runtime DLLs PostgreSQL imports that neither System32 nor
// pgRoot/bin has. It is always empty off Windows.
func MissingVCRuntime(pgRoot string) ([]string, error) {
	sys := system32Dir()
	if sys == "" {
		return nil, nil
	}
	need, err := VCRuntimeImports(pgRoot)
	if err != nil {
		return nil, err
	}
	return missingIn(need, sys, filepath.Join(pgRoot, "bin")), nil
}

func missingIn(dlls []string, dirs ...string) []string {
	var out []string
	for _, d := range dlls {
		found := false
		for _, dir := range dirs {
			if fi, err := os.Stat(filepath.Join(dir, d)); err == nil && fi.Mode().IsRegular() {
				found = true
				break
			}
		}
		if !found {
			out = append(out, d)
		}
	}
	return out
}

// CopyVCRuntime copies the VC++ runtime DLLs that PostgreSQL imports and that System32 and
// pgRoot/bin lack from fromDir (the app-local copies shipped next to ikemen-host.exe) into
// pgRoot/bin. It returns the names copied; DLLs fromDir lacks are left for MissingVCRuntime.
func CopyVCRuntime(pgRoot, fromDir string) ([]string, error) {
	need, err := VCRuntimeImports(pgRoot)
	if err != nil {
		return nil, err
	}
	dirs := []string{filepath.Join(pgRoot, "bin")}
	if sys := system32Dir(); sys != "" {
		dirs = append(dirs, sys)
	}
	var copied []string
	for _, d := range missingIn(need, dirs...) {
		src := filepath.Join(fromDir, d)
		b, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(pgRoot, "bin", d), b, 0o755); err != nil {
			return copied, fmt.Errorf("programs: %w", err)
		}
		copied = append(copied, d)
	}
	return copied, nil
}
