package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Reads the post-processing shaders listed in [Video] ExternalShaders for the given renderer.
// OpenGL and GLES read <name>.vert and <name>.frag; Vulkan reads the precompiled <name>.vert.spv
// and <name>.frag.spv. A shader whose files can't be read is skipped with a warning: the list is
// saved in config.ini, so stopping here would stop every later start too.
// The result is [0] vertex sources and [1] fragment sources, one entry per loaded shader, in
// config order, and names holds each loaded shader's path for messages. Renderers size their
// post-processing chain from it, not from the config list.
func loadExternalShaders(renderName string, locations []string, warn func(string)) (shaders [][][]byte, names []string) {
	var vertExt, fragExt string
	switch {
	case strings.HasPrefix(renderName, "OpenGL"):
		vertExt, fragExt = ".vert", ".frag"
	case strings.HasPrefix(renderName, "Vulkan"):
		vertExt, fragExt = ".vert.spv", ".frag.spv"
	default:
		return nil, nil
	}
	shaders = make([][][]byte, 2)
	for _, location := range locations {
		location = strings.Replace(location, "\\", "/", -1)
		vert, errV := os.ReadFile(location + vertExt)
		frag, errF := os.ReadFile(location + fragExt)
		if errV != nil || errF != nil {
			err := errV
			if err == nil {
				err = errF
			}
			warn(fmt.Sprintf("Warning: skipping shader %v on %v: %v", location, renderName, err))
			continue
		}
		shaders[0] = append(shaders[0], vert)
		shaders[1] = append(shaders[1], frag)
		names = append(names, location)
	}
	return shaders, names
}

// Logs a problem with an external shader where the player can find it
// (logcat on Android, stderr elsewhere)
func logShaderWarning(msg string) {
	if runtime.GOOS == "android" {
		Logcat(msg)
	} else {
		LogMessage("%s", msg)
	}
}

// Number of external post-processing shaders that loadExternalShaders returned
func externalShaderCount(shaders [][][]byte) int {
	if len(shaders) < 2 {
		return 0
	}
	return min(len(shaders[0]), len(shaders[1]))
}

// Path of the i-th loaded external shader, for messages
func externalShaderName(i int) string {
	if i >= 0 && i < len(sys.externalShaderNames) {
		return sys.externalShaderNames[i]
	}
	return fmt.Sprintf("#%v", i)
}
