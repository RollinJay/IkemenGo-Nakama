package api

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// exeName is the program's file name on this system.
func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// CopySelf copies this program into <root>/bin (spec §4.4 "Stable path first"), and on Windows
// also ikemen-host-bg.exe and the VC++ runtime DLLs (vcruntime140*.dll, msvcp140*.dll) when
// they lie next to it, and returns the copy autostart must run: <root>/bin/ikemen-host, or on
// Windows <root>\bin\ikemen-host-bg.exe (no console window) when it exists. The DLLs go along
// because programs.CopyVCRuntime takes them from the running program's folder when a
// PostgreSQL install or update needs them, and after autostart that folder is <root>/bin.
func CopySelf(root string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return "", err
	}
	main := filepath.Join(bin, exeName("ikemen-host"))
	srcBase := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	if strings.HasSuffix(srcBase, "-bg") {
		// Running as the -bg twin: copy the console program from next to it when present.
		if alt := filepath.Join(filepath.Dir(exe), exeName("ikemen-host")); fileExists(alt) {
			if err := copyExe(alt, main); err != nil {
				return "", err
			}
		}
		if err := copyExe(exe, filepath.Join(bin, exeName("ikemen-host-bg"))); err != nil {
			return "", err
		}
	} else if err := copyExe(exe, main); err != nil {
		return "", err
	}
	if err := copyRuntimeDLLs(filepath.Dir(exe), bin); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		bg := filepath.Join(bin, exeName("ikemen-host-bg"))
		if src := filepath.Join(filepath.Dir(exe), exeName("ikemen-host-bg")); fileExists(src) {
			if err := copyExe(src, bg); err != nil {
				return "", err
			}
		}
		if fileExists(bg) {
			return bg, nil
		}
	}
	if !fileExists(main) {
		return "", errors.New("no ikemen-host program to copy")
	}
	return main, nil
}

// vcRuntimePatterns name the app-local VC++ runtime DLLs the Windows zips ship next to
// ikemen-host.exe (the files programs.CopyVCRuntime looks for).
var vcRuntimePatterns = []string{"vcruntime140*.dll", "msvcp140*.dll"}

// copyRuntimeDLLs copies the VC++ runtime DLLs in fromDir into bin. Only the Windows zips carry
// them, so elsewhere it finds nothing to copy.
func copyRuntimeDLLs(fromDir, bin string) error {
	ents, err := os.ReadDir(fromDir)
	if err != nil {
		return nil // nothing to copy from; the program itself was already copied
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		name := strings.ToLower(e.Name())
		for _, pat := range vcRuntimePatterns {
			if ok, _ := filepath.Match(pat, name); ok {
				if err := copyExe(filepath.Join(fromDir, e.Name()), filepath.Join(bin, name)); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// copyExe copies src to dst through a temporary file and a rename. Copying a file onto itself
// does nothing.
func copyExe(src, dst string) error {
	if a, err := os.Stat(src); err == nil {
		if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o755)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("copying %s to %s: %w", filepath.Base(src), dst, err)
	}
	return nil
}
