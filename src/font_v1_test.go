package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// writeTestFntV1 writes a v1 (MUGEN 1.0) font: an 8-bit PCX of w x h
// pixels, all colour 1, and the text section txt.
func writeTestFntV1(t *testing.T, w, h int, txt string) string {
	t.Helper()
	var pcx bytes.Buffer
	hdr := make([]byte, 128)
	hdr[0], hdr[1], hdr[2], hdr[3] = 10, 5, 1, 8
	binary.LittleEndian.PutUint16(hdr[8:], uint16(w-1))
	binary.LittleEndian.PutUint16(hdr[10:], uint16(h-1))
	hdr[65] = 1
	binary.LittleEndian.PutUint16(hdr[66:], uint16(w))
	pcx.Write(hdr)
	for i := 0; i < w*h; i++ {
		pcx.Write([]byte{0xC1, 1})
	}
	pcx.WriteByte(0x0C)
	pcx.Write(make([]byte, 768))
	var f bytes.Buffer
	f.WriteString("ElecbyteFnt\x00")
	head := []uint32{0, 32, uint32(pcx.Len()), uint32(32 + pcx.Len()), uint32(len(txt))}
	binary.Write(&f, binary.LittleEndian, uint16(0))
	binary.Write(&f, binary.LittleEndian, uint16(1))
	for _, v := range head[1:] {
		binary.Write(&f, binary.LittleEndian, v)
	}
	f.Write(pcx.Bytes())
	f.WriteString(txt)
	path := filepath.Join(t.TempDir(), "test.fnt")
	if err := os.WriteFile(path, f.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A map line for the '[' character ("[ 4 4") is a glyph, not the start of
// a section: the glyphs after it load too (HDBZ's name font maps "[" before
// "?", "!", "-" and "'", which were lost), and the section after the map is
// still read.
func TestFntV1MapBracketGlyph(t *testing.T) {
	// The glyphs' textures are made on the main thread, which a test has
	// not got: what the load queued there is dropped.
	defer func() {
		for len(sys.mainThreadTask) > 0 {
			<-sys.mainThreadTask
		}
	}()
	path := writeTestFntV1(t, 16, 2, "[Map]\nA 0 4\n[ 4 4\n- 8 4\n] 12 4\n\n[Def]\nSize = 4,2\nSpacing = 1,0\nType = Variable\n")
	f, err := loadFntV1(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []rune{'A', '[', '-', ']'} {
		fci := f.images[0][c]
		if fci == nil {
			t.Errorf("glyph %q was not loaded", c)
			continue
		}
		if fci.w != 4 {
			t.Errorf("glyph %q width %d, want 4", c, fci.w)
		}
	}
	if f.Size != [2]uint16{4, 2} || f.Spacing[0] != 1 {
		t.Errorf("[Def] after the map: size %v spacing %v", f.Size, f.Spacing)
	}
}
