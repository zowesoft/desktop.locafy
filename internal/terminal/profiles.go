package terminal

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Profile is a shell the operator can start a tab with: the program, the
// arguments that make it interactive, and the name the picker shows. This is
// the same choice VS Code offers as terminal profiles, discovered from what is
// installed rather than configured by hand.
type Profile struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	// Default marks the one a tab starts with when the operator has not chosen.
	Default bool `json:"default"`
}

// ErrNoProfile is returned when a tab asks for a shell this machine no longer
// has, so the caller can pick another rather than start the wrong one.
var ErrNoProfile = errors.New("that shell is not installed on this machine")

// profileSource is the seam a test stubs in place of this machine's shells.
var profileSource = DiscoverProfiles

// DiscoverProfiles lists the shells installed on this machine, best first. A
// global and a project tab both offer the same list.
func DiscoverProfiles() []Profile {
	if runtime.GOOS == "windows" {
		return windowsProfiles()
	}
	return unixProfiles()
}

// windowsProfiles finds PowerShell 7, Windows PowerShell, Command Prompt, Git
// Bash and Nushell. The first one found is the default, following ADR-0024's
// order. WSL distributions are not listed: wsl.exe starts but prints nothing on
// the pseudo-console Locafy creates (a hidden or visible window and an
// inherited or explicit environment all behave the same), so offering one would
// open a tab that never shows a prompt.
func windowsProfiles() []Profile {
	var profiles []Profile

	if path := firstProgram("pwsh.exe", filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe")); path != "" {
		profiles = append(profiles, Profile{
			ID:          "powershell-7",
			Name:        "PowerShell 7",
			Description: "pwsh",
			Command:     path,
		})
	}

	if path := firstProgram("powershell.exe", filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")); path != "" {
		profiles = append(profiles, Profile{
			ID:          "windows-powershell",
			Name:        "Windows PowerShell",
			Description: "powershell.exe",
			Command:     path,
		})
	}

	if path := firstProgram("cmd.exe", os.Getenv("COMSPEC"), filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")); path != "" {
		profiles = append(profiles, Profile{
			ID:          "command-prompt",
			Name:        "Command Prompt",
			Description: "cmd.exe",
			Command:     path,
		})
	}

	gitBash := firstProgram(
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
	)
	if gitBash != "" {
		profiles = append(profiles, Profile{
			ID:          "git-bash",
			Name:        "Git Bash",
			Description: "bash.exe",
			Command:     gitBash,
			Args:        []string{"--login", "-i"},
		})
	}

	if path := firstProgram("nu.exe", "nu"); path != "" {
		profiles = append(profiles, Profile{
			ID:          "nushell",
			Name:        "Nushell",
			Description: "nu",
			Command:     path,
		})
	}

	if len(profiles) > 0 {
		profiles[0].Default = true
	}
	return profiles
}

// unixProfiles offers the login shell first, then the common shells that exist.
func unixProfiles() []Profile {
	var profiles []Profile
	seen := map[string]bool{}
	add := func(id string, name string, path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		profiles = append(profiles, Profile{ID: id, Name: name, Description: path, Command: path})
	}

	add("login-shell", "Login shell", executablePath(os.Getenv("SHELL")))
	add("zsh", "Zsh", executablePath("/bin/zsh"))
	add("bash", "Bash", executablePath("/bin/bash"))
	add("fish", "fish", executablePath("/usr/bin/fish"))
	add("sh", "sh", executablePath("/bin/sh"))

	if len(profiles) > 0 {
		profiles[0].Default = true
	}
	return profiles
}

// firstProgram returns the first candidate that names an installed program,
// whether it was an absolute path or a name found on PATH.
func firstProgram(candidates ...string) string {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if filepath.IsAbs(candidate) {
			if !isFile(candidate) {
				continue
			}
			return candidate
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path
		}
	}
	return ""
}

func executablePath(candidate string) string {
	if candidate == "" || !isFile(candidate) {
		return ""
	}
	return candidate
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
