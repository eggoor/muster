package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Dirs holds the resolved host config, user config, and state directories.
type Dirs struct {
	HostConfig string
	UserConfig string
	State      string
}

// Resolve returns directories for the given OS and environment.
// env must return the value of an environment variable (empty if unset).
// home is the user's home directory.
func Resolve(env func(string) string, goos, home string) (Dirs, error) {
	if env == nil {
		return Dirs{}, errors.New("env function is nil")
	}
	switch goos {
	case "windows":
		return resolveWindows(env)
	default:
		// Unix-like, including darwin, linux, freebsd, etc.
		return resolveUnix(env, home)
	}
}

func resolveUnix(env func(string) string, home string) (Dirs, error) {
	host := env("MUSTER_HOST_CONFIG_DIR")
	if host == "" {
		host = "/etc/muster"
	}

	user := env("MUSTER_CONFIG_DIR")
	if user == "" {
		if xdg := env("XDG_CONFIG_HOME"); xdg != "" {
			user = joinUnix(xdg, "muster")
		} else {
			if home == "" {
				return Dirs{}, fmt.Errorf("cannot resolve user config dir: home is empty and XDG_CONFIG_HOME/MUSTER_CONFIG_DIR not set")
			}
			user = joinUnix(home, ".config", "muster")
		}
	}

	state := env("MUSTER_STATE_DIR")
	if state == "" {
		if xdg := env("XDG_STATE_HOME"); xdg != "" {
			state = joinUnix(xdg, "muster")
		} else {
			if home == "" {
				return Dirs{}, fmt.Errorf("cannot resolve state dir: home is empty and XDG_STATE_HOME/MUSTER_STATE_DIR not set")
			}
			state = joinUnix(home, ".local", "state", "muster")
		}
	}

	return Dirs{HostConfig: host, UserConfig: user, State: state}, nil
}

func resolveWindows(env func(string) string) (Dirs, error) {
	host := env("MUSTER_HOST_CONFIG_DIR")
	if host == "" {
		pd := env("ProgramData")
		if pd == "" {
			return Dirs{}, fmt.Errorf("cannot resolve host config dir: ProgramData is empty and MUSTER_HOST_CONFIG_DIR not set")
		}
		host = joinWindows(pd, "muster")
	}

	user := env("MUSTER_CONFIG_DIR")
	if user == "" {
		appData := env("APPDATA")
		if appData == "" {
			return Dirs{}, fmt.Errorf("cannot resolve user config dir: APPDATA is empty and MUSTER_CONFIG_DIR not set")
		}
		user = joinWindows(appData, "muster")
	}

	state := env("MUSTER_STATE_DIR")
	if state == "" {
		local := env("LOCALAPPDATA")
		if local == "" {
			return Dirs{}, fmt.Errorf("cannot resolve state dir: LOCALAPPDATA is empty and MUSTER_STATE_DIR not set")
		}
		state = joinWindows(local, "muster", "state")
	}

	return Dirs{HostConfig: host, UserConfig: user, State: state}, nil
}

func joinUnix(elem ...string) string {
	// Use forward slashes regardless of host.
	cleaned := make([]string, 0, len(elem))
	for i, e := range elem {
		if i > 0 {
			e = strings.TrimPrefix(e, "/")
		}
		e = strings.TrimSuffix(e, "/")
		if e != "" {
			cleaned = append(cleaned, e)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return strings.Join(cleaned, "/")
}

func joinWindows(elem ...string) string {
	// Use backslashes regardless of host.
	cleaned := make([]string, 0, len(elem))
	for i, e := range elem {
		e = strings.ReplaceAll(e, "/", "\\")
		if i > 0 {
			e = strings.TrimPrefix(e, "\\")
		}
		e = strings.TrimSuffix(e, "\\")
		if e != "" {
			cleaned = append(cleaned, e)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return strings.Join(cleaned, "\\")
}

// Default resolves directories using the real environment.
func Default() (Dirs, error) {
	home, _ := os.UserHomeDir()
	return Resolve(os.Getenv, runtime.GOOS, home)
}

// Join joins path elements using the OS-appropriate separator for the given goos.
// This is mainly useful for callers that need to construct paths under a resolved dir.
func Join(goos string, elem ...string) string {
	if goos == "windows" {
		return joinWindows(elem...)
	}
	// For actual host operations prefer filepath.Join; this uses forward slashes
	// for consistency in Unix-like test expectations.
	if runtime.GOOS == "windows" && goos != "windows" {
		return joinUnix(elem...)
	}
	return filepath.Join(elem...)
}
