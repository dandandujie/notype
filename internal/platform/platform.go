package platform

import (
	"regexp"
	"runtime"
	"strings"
)

// OS represents a normalized desktop operating system, matching freefall/platforms.py.
type OS string

const (
	MacOS   OS = "macos"
	Windows OS = "windows"
	Linux   OS = "linux"
)

// Current returns the normalized OS of the running binary.
func Current() OS {
	switch runtime.GOOS {
	case "windows":
		return Windows
	case "linux":
		return Linux
	default:
		return MacOS
	}
}

// Normalize coerces user or config platform strings into a valid OS.
func Normalize(raw string) OS {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "windows", "win", "win32":
		return Windows
	case "linux":
		return Linux
	case "macos", "darwin", "osx", "mac":
		return MacOS
	default:
		return Current()
	}
}

// DisplayName returns the human-readable OS name used in prompts and UI.
func DisplayName(o OS) string {
	switch o {
	case Windows:
		return "Windows"
	case Linux:
		return "Linux"
	default:
		return "macOS"
	}
}

// Modifier returns the primary shortcut modifier ("cmd" on macOS, "ctrl" on Windows/Linux).
func Modifier(o OS) string {
	if o == MacOS {
		return "cmd"
	}
	return "ctrl"
}

// RedoShortcut returns the OS-standard redo chord.
func RedoShortcut(o OS) string {
	if o == MacOS {
		return "cmd+shift+z"
	}
	return "ctrl+y"
}

// BackShortcut returns the OS-standard browser/app back chord.
func BackShortcut(o OS) string {
	if o == MacOS {
		return "cmd+["
	}
	return "alt+left"
}

// ForwardShortcut returns the OS-standard browser/app forward chord.
func ForwardShortcut(o OS) string {
	if o == MacOS {
		return "cmd+]"
	}
	return "alt+right"
}

// DefaultTalkShortcut returns a non-conflicting global shortcut per OS.
func DefaultTalkShortcut(o OS) string {
	if o == Windows || o == Linux {
		return "Alt+Space"
	}
	return "Ctrl+Space"
}

// DefaultExcludedApps returns default password managers and keychains to never observe or control.
func DefaultExcludedApps(o OS) []string {
	switch o {
	case Windows:
		return []string{
			"1password.exe",
			"bitwarden.exe",
			"keepassxc.exe",
			"keepass.exe",
			"enpass.exe",
		}
	case Linux:
		return []string{
			"1password",
			"bitwarden",
			"keepassxc",
			"org.keepassxc.KeePassXC",
			"seahorse",
		}
	default:
		return []string{
			"com.1password.1password",
			"com.agilebits.onepassword7",
			"com.apple.keychainaccess",
			"com.bitwarden.desktop",
			"org.keepassxc.keepassxc",
		}
	}
}

// IsDangerousCombo reports whether a key combo quits an app, closes a window, or permanently deletes files.
// Aligned with freefall/safety/gate.py across macOS, Windows, and Linux.
func IsDangerousCombo(o OS, combo string) (bool, string) {
	norm := normalizeCombo(combo)
	switch o {
	case MacOS:
		switch norm {
		case "cmd+q":
			return true, "退出当前应用 (cmd+q)"
		case "cmd+backspace", "cmd+delete":
			return true, "删除选中文件 (cmd+delete)"
		case "cmd+shift+backspace", "cmd+shift+delete":
			return true, "清空废纸篓 (cmd+shift+delete)"
		}
	case Windows, Linux:
		switch norm {
		case "alt+f4":
			return true, "关闭当前应用窗口 (alt+f4)"
		case "shift+delete", "shift+del":
			return true, "永久删除选中文件 (shift+delete)"
		}
	}
	return false, ""
}

func normalizeCombo(combo string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(combo)), "+")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	return strings.Join(cleaned, "+")
}

var (
	reUnixDangerousShell = regexp.MustCompile(`(?i)(?:\brm\s+-[a-z]*r[a-z]*f|\brm\s+-[a-z]*f[a-z]*r|\b(?:curl|wget)\b[^|\r\n]*\|\s*(?:env\s+|sudo\s+)?(?:ba|z|da|k|a|c|tc|mk|ya)?sh\b|\bsudo\s+rm\b|\bmkfs\b|\bdd\s+if=)`)
	reWinDangerousShell  = regexp.MustCompile(`(?i)(?:\bremove-item\b[^\r\n]*-recurse[^\r\n]*-force|\bdel\s+/[sqf]|\brd\s+/s\s+/q|\bformat\s+[a-z]:|\b(?:invoke-expression|iex)\b[^\r\n]*(?:irm|iwr|invoke-webrequest|invoke-restmethod|downloadstring))`)
)

// IsDangerousShellText detects destructive shell or PowerShell text before typing it.
func IsDangerousShellText(o OS, text string) (bool, string) {
	if reUnixDangerousShell.MatchString(text) {
		return true, "检测到高危 Shell 命令（如 rm -rf / curl|sh），已强制拦截"
	}
	if o == Windows && reWinDangerousShell.MatchString(text) {
		return true, "检测到高危 Windows/PowerShell 命令（如 Remove-Item -Recurse -Force / iex），已强制拦截"
	}
	return false, ""
}
