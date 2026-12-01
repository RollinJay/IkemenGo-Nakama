package programs

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// craftPE builds a minimal PE32+ file whose import table names the given DLLs, each importing
// one function by name.
func craftPE(t *testing.T, dlls ...string) []byte {
	t.Helper()
	const (
		secRVA  = 0x1000
		secRaw  = 0x200
		secSize = 0x400
	)
	sec := make([]byte, secSize)
	descOff := 0
	strOff := 20 * (len(dlls) + 1) // descriptors plus the zero terminator
	for _, d := range dlls {
		nameRVA := secRVA + strOff
		strOff += copy(sec[strOff:], d) + 1
		strOff = (strOff + 7) &^ 7
		thunkRVA := secRVA + strOff
		hintRVA := thunkRVA + 16 // thunk entry + zero entry
		binary.LittleEndian.PutUint64(sec[strOff:], uint64(hintRVA))
		strOff += 16
		strOff += 2 + copy(sec[strOff+2:], "memcpy") + 1
		strOff = (strOff + 7) &^ 7
		binary.LittleEndian.PutUint32(sec[descOff:], uint32(thunkRVA))    // OriginalFirstThunk
		binary.LittleEndian.PutUint32(sec[descOff+12:], uint32(nameRVA))  // Name
		binary.LittleEndian.PutUint32(sec[descOff+16:], uint32(thunkRVA)) // FirstThunk
		descOff += 20
	}
	if strOff > secSize {
		t.Fatal("section too small")
	}
	var b bytes.Buffer
	dos := make([]byte, 0x40)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[0x3c:], 0x40)
	b.Write(dos)
	b.WriteString("PE\x00\x00")
	oh := pe.OptionalHeader64{Magic: 0x20b, SizeOfImage: secRVA + secSize, SizeOfHeaders: secRaw,
		SectionAlignment: 0x1000, FileAlignment: 0x200, NumberOfRvaAndSizes: 16}
	oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_IMPORT] = pe.DataDirectory{VirtualAddress: secRVA, Size: uint32(20 * (len(dlls) + 1))}
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, NumberOfSections: 1,
		SizeOfOptionalHeader: uint16(binary.Size(oh)), Characteristics: 0x22})
	binary.Write(&b, binary.LittleEndian, oh)
	sh := pe.SectionHeader32{VirtualSize: secSize, VirtualAddress: secRVA, SizeOfRawData: secSize,
		PointerToRawData: secRaw, Characteristics: 0xC0000040}
	copy(sh.Name[:], ".idata")
	binary.Write(&b, binary.LittleEndian, sh)
	b.Write(make([]byte, secRaw-b.Len()))
	b.Write(sec)
	return b.Bytes()
}

func TestPEImports(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "postgres.exe")
	os.WriteFile(p, craftPE(t, "KERNEL32.dll", "VCRUNTIME140.dll", "api-ms-win-crt-runtime-l1-1-0.dll"), 0o644)
	got, err := PEImports(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"KERNEL32.dll", "VCRUNTIME140.dll", "api-ms-win-crt-runtime-l1-1-0.dll"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PEImports = %v, want %v", got, want)
	}
	// The crafted file is a real PE as far as debug/pe is concerned.
	f, err := pe.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	syms, _ := f.ImportedSymbols()
	f.Close()
	if len(syms) != 3 || syms[1] != "memcpy:VCRUNTIME140.dll" {
		t.Fatalf("debug/pe sees %v", syms)
	}
	os.WriteFile(filepath.Join(dir, "notpe.exe"), []byte("hello"), 0o644)
	if _, err := PEImports(filepath.Join(dir, "notpe.exe")); err == nil {
		t.Fatal("non-PE accepted")
	}
}

func TestVCRuntimeImportsAndCopy(t *testing.T) {
	old := system32Dir
	system32Dir = func() string { return "" } // Wine and Windows ship their own copies
	t.Cleanup(func() { system32Dir = old })
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	os.MkdirAll(filepath.Join(root, "lib"), 0o755)
	os.WriteFile(filepath.Join(root, "bin", "postgres.exe"), craftPE(t, "KERNEL32.dll", "VCRUNTIME140.dll"), 0o644)
	os.WriteFile(filepath.Join(root, "bin", "initdb.exe"), craftPE(t, "KERNEL32.dll"), 0o644)
	os.WriteFile(filepath.Join(root, "lib", "plpgsql.dll"), craftPE(t, "msvcp140.dll", "vcruntime140_1.dll"), 0o644)
	got, err := VCRuntimeImports(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"msvcp140.dll", "vcruntime140.dll", "vcruntime140_1.dll"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("VCRuntimeImports = %v, want %v", got, want)
	}
	clean := t.TempDir()
	os.MkdirAll(filepath.Join(clean, "bin"), 0o755)
	os.WriteFile(filepath.Join(clean, "bin", "postgres.exe"), craftPE(t, "KERNEL32.dll"), 0o644)
	if got, _ := VCRuntimeImports(clean); len(got) != 0 {
		t.Fatalf("no VC++ imports expected, got %v", got)
	}

	if m := missingIn(want, filepath.Join(root, "bin")); !reflect.DeepEqual(m, want) {
		t.Fatalf("missingIn = %v", m)
	}
	appDir := t.TempDir() // app-local copies next to ikemen-host.exe; one is absent
	os.WriteFile(filepath.Join(appDir, "vcruntime140.dll"), []byte("dll"), 0o644)
	os.WriteFile(filepath.Join(appDir, "msvcp140.dll"), []byte("dll"), 0o644)
	copied, err := CopyVCRuntime(root, appDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(copied, []string{"msvcp140.dll", "vcruntime140.dll"}) {
		t.Fatalf("copied %v", copied)
	}
	if m := missingIn(want, filepath.Join(root, "bin")); !reflect.DeepEqual(m, []string{"vcruntime140_1.dll"}) {
		t.Fatalf("still missing %v", m)
	}
	if again, _ := CopyVCRuntime(root, appDir); len(again) != 0 {
		t.Fatalf("copied twice: %v", again)
	}
}
