package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeShaderFiles(t *testing.T, dir, name string, exts ...string) string {
	t.Helper()
	base := filepath.Join(dir, name)
	for _, ext := range exts {
		if err := os.WriteFile(base+ext, []byte(name+ext), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return base
}

func TestLoadExternalShadersVulkanSkipsMissingSpv(t *testing.T) {
	dir := t.TempDir()
	// Has GLSL only, like a shader dropped in without SPIR-V
	noSpv := writeShaderFiles(t, dir, "No Spv", ".vert", ".frag")
	// Has only one of the two SPIR-V files
	halfSpv := writeShaderFiles(t, dir, "Half", ".vert.spv", ".frag")
	good1 := writeShaderFiles(t, dir, "RA NTSC", ".vert", ".frag", ".vert.spv", ".frag.spv")
	good2 := writeShaderFiles(t, dir, "Scanline", ".vert", ".frag", ".vert.spv", ".frag.spv")

	var warnings []string
	shaders, names := loadExternalShaders("Vulkan 1.3", []string{noSpv, good1, halfSpv, good2}, func(s string) {
		warnings = append(warnings, s)
	})

	if got := externalShaderCount(shaders); got != 2 {
		t.Fatalf("loaded %d shaders, want 2", got)
	}
	if string(shaders[0][0]) != "RA NTSC.vert.spv" || string(shaders[1][0]) != "RA NTSC.frag.spv" {
		t.Errorf("first shader = %q, %q", shaders[0][0], shaders[1][0])
	}
	if string(shaders[0][1]) != "Scanline.vert.spv" || string(shaders[1][1]) != "Scanline.frag.spv" {
		t.Errorf("second shader = %q, %q", shaders[0][1], shaders[1][1])
	}
	if len(names) != 2 || names[0] != good1 || names[1] != good2 {
		t.Errorf("names = %q", names)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "No Spv") || !strings.Contains(warnings[1], "Half") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestLoadExternalShadersVulkanAllMissing(t *testing.T) {
	dir := t.TempDir()
	noSpv := writeShaderFiles(t, dir, "Only GLSL", ".vert", ".frag")
	var warnings []string
	shaders, names := loadExternalShaders("Vulkan 1.3", []string{noSpv}, func(s string) {
		warnings = append(warnings, s)
	})
	// Two empty lists: the Vulkan renderer then builds only its identity pass
	if len(shaders) != 2 || externalShaderCount(shaders) != 0 || len(names) != 0 {
		t.Fatalf("shaders = %v, names = %v", shaders, names)
	}
	if len(warnings) != 1 {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestLoadExternalShadersOpenGL(t *testing.T) {
	dir := t.TempDir()
	good := writeShaderFiles(t, dir, "HQ2x", ".vert", ".frag", ".vert.spv", ".frag.spv")
	// SPIR-V only: OpenGL can't use it
	spvOnly := writeShaderFiles(t, dir, "Spv Only", ".vert.spv", ".frag.spv")
	missing := filepath.Join(dir, "Gone")

	var warnings []string
	// Backslashes from a Windows config.ini still load
	shaders, names := loadExternalShaders("OpenGL 3.3", []string{spvOnly, strings.ReplaceAll(good, "/", "\\"), missing}, func(s string) {
		warnings = append(warnings, s)
	})
	if externalShaderCount(shaders) != 1 {
		t.Fatalf("loaded %d shaders, want 1", externalShaderCount(shaders))
	}
	if string(shaders[0][0]) != "HQ2x.vert" || string(shaders[1][0]) != "HQ2x.frag" {
		t.Errorf("shader = %q, %q", shaders[0][0], shaders[1][0])
	}
	if len(names) != 1 || names[0] != good {
		t.Errorf("names = %q", names)
	}
	if len(warnings) != 2 {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestExternalShaderCount(t *testing.T) {
	if externalShaderCount(nil) != 0 {
		t.Error("nil should count 0")
	}
	if externalShaderCount([][][]byte{{[]byte("a")}, {}}) != 0 {
		t.Error("mismatched lists should count the shorter one")
	}
}
