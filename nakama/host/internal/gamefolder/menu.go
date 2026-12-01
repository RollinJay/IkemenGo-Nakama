package gamefolder

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// AddOnlineMenuItems adds the missing online items among items to the screenpack's
// [Title Info] (§1.1 step 10(f)) and returns the backup it made of the file first ("" when
// nothing was missing). With a menunetwork submenu the lines are
// menu.itemname.menunetwork.<item> = <TEXT>, inserted after the last
// menu.itemname.menunetwork.online* line, else just before menu.itemname.menunetwork.back,
// else after the last menu.itemname.menunetwork.<item> line with no further dot (never inside
// a deeper submenu such as menunetwork.serverjoin.*). Without one they are top-level
// menu.itemname.<item> lines, just before menu.itemname.exit when present. User menu items
// keep file order (src/menu_order.go), so the spot decides where the item shows.
func AddOnlineMenuItems(dir string, items []string) (backup string, err error) {
	for _, it := range items {
		if !slices.Contains(OnlineItems, it) {
			return "", fmt.Errorf("gamefolder: %q is not an online menu item", it)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	motif := filepath.Join(abs, filepath.FromSlash(motifPath(abs)))
	text, err := os.ReadFile(motif)
	if err != nil {
		return "", fmt.Errorf("gamefolder: %w", err)
	}
	out, changed, err := insertMenuItems(text, items)
	if err != nil {
		return "", err
	}
	if !changed {
		return "", nil
	}
	fi, err := os.Stat(motif)
	if err != nil {
		return "", fmt.Errorf("gamefolder: %w", err)
	}
	backup = motif + ".bak-" + time.Now().Format("20060102-150405")
	if err := writeBackup(backup, text, fi.Mode().Perm()); err != nil {
		return "", err
	}
	if err := writeAtomic(motif, out, fi.Mode().Perm()); err != nil {
		return backup, err
	}
	return backup, nil
}

// insertMenuItems is AddOnlineMenuItems on the file's bytes. It keeps the file's line endings
// and BOM.
func insertMenuItems(text []byte, items []string) ([]byte, bool, error) {
	bom := bytes.HasPrefix(text, []byte("\xef\xbb\xbf"))
	eol := "\n"
	if bytes.Contains(text, []byte("\r\n")) {
		eol = "\r\n"
	}
	trailingEOL := bytes.HasSuffix(text, []byte("\n"))
	lines := splitLines(text)
	start, end := titleInfo(lines)
	if start < 0 {
		return nil, false, fmt.Errorf("gamefolder: the screenpack has no [Title Info] section")
	}
	keys := menuKeys(lines, start, end)
	network := keys["menu.itemname.menunetwork"]
	var missing []string
	for _, it := range OnlineItems {
		if slices.Contains(items, it) && !keys["menu.itemname."+it] && !keys["menu.itemname.menunetwork."+it] {
			missing = append(missing, it)
		}
	}
	if len(missing) == 0 {
		return text, false, nil
	}

	prefix := "menu.itemname."
	if network {
		prefix = "menu.itemname.menunetwork."
	}
	// Where: after (insertAfter true) or before the anchor line.
	anchor, after := -1, true
	lastDirect := -1
	for i := start + 1; i < end; i++ {
		k := lineKey(lines[i])
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok || rest == "" || strings.Contains(rest, ".") {
			continue
		}
		lastDirect = i
		if strings.HasPrefix(rest, "online") {
			anchor, after = i, true
		}
	}
	if anchor < 0 {
		back := prefix + "back"
		if !network {
			back = "menu.itemname.exit"
		}
		for i := start + 1; i < end; i++ {
			if lineKey(lines[i]) == back {
				anchor, after = i, false
				break
			}
		}
	}
	if anchor < 0 && lastDirect >= 0 {
		anchor, after = lastDirect, true
	}
	if anchor < 0 {
		// No menu lines at all: the end of the section, before its trailing blank lines.
		anchor, after = end-1, true
		for anchor > start && strings.TrimSpace(lines[anchor]) == "" {
			anchor--
		}
	}

	// Style: the anchor line's indentation and quoting.
	ref := lines[anchor]
	if lineKey(ref) == "" && lastDirect >= 0 {
		ref = lines[lastDirect]
	}
	indent := ref[:len(ref)-len(strings.TrimLeft(ref, " \t"))]
	quote := false
	if _, v, ok := strings.Cut(stripComment(ref), "="); ok {
		quote = strings.HasPrefix(strings.TrimSpace(v), `"`)
	}
	var add []string
	for _, it := range missing {
		v := itemText[it]
		if quote {
			v = `"` + v + `"`
		}
		add = append(add, indent+prefix+it+" = "+v)
	}
	at := anchor
	if after {
		at = anchor + 1
	}
	lines = slices.Insert(lines, at, add...)
	var b bytes.Buffer
	if bom {
		b.WriteString("\xef\xbb\xbf")
	}
	b.WriteString(strings.Join(lines, eol))
	if trailingEOL {
		b.WriteString(eol)
	}
	return b.Bytes(), true, nil
}

// writeBackup writes a .bak-<date> copy, unless one with that name exists: two edits in the
// same second must keep the older backup, the one closer to the user's own file.
func writeBackup(path string, data []byte, perm os.FileMode) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	}
	return writeAtomic(path, data, perm)
}

// writeAtomic writes data through a temporary file and a rename, with perm.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	if err := f.Chmod(perm); err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("gamefolder: %w", err)
	}
	ok = true
	return nil
}
