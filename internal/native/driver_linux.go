//go:build linux

package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LinuxDriver implements native.Driver in pure Go (CGO_ENABLED=0) supporting X11 and Wayland.
type LinuxDriver struct {
	mu       sync.Mutex
	wayland  bool
	lastHash string
}

// NewDefaultDriver returns the pure-Go Linux X11/Wayland driver.
func NewDefaultDriver() Driver {
	return &LinuxDriver{
		wayland: os.Getenv("WAYLAND_DISPLAY") != "",
	}
}

func (d *LinuxDriver) CheckPermissions(ctx context.Context) (PermissionsStatus, error) {
	return PermissionsStatus{
		ScreenRecording: true,
		Accessibility:   true,
		Microphone:      true,
	}, nil
}

func (d *LinuxDriver) OpenPermissionPane(pane string) error {
	if _, err := exec.LookPath("gnome-control-center"); err == nil {
		return exec.Command("gnome-control-center", "privacy").Start()
	}
	return nil
}

func (d *LinuxDriver) FrontmostApp(ctx context.Context) (AppInfo, error) {
	if !d.wayland {
		if _, err := exec.LookPath("xdotool"); err == nil {
			winID, err := exec.CommandContext(ctx, "xdotool", "getactivewindow").Output()
			if err == nil {
				id := strings.TrimSpace(string(winID))
				nameOut, _ := exec.CommandContext(ctx, "xdotool", "getwindowname", id).Output()
				pidOut, _ := exec.CommandContext(ctx, "xdotool", "getwindowpid", id).Output()
				pid, _ := strconv.Atoi(strings.TrimSpace(string(pidOut)))
				procName := ""
				if pid > 0 {
					if comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
						procName = strings.TrimSpace(string(comm))
					}
				}
				title := strings.TrimSpace(string(nameOut))
				if procName == "" {
					procName = title
				}
				return AppInfo{
					Name:     title,
					BundleID: strings.ToLower(procName),
					PID:      pid,
				}, nil
			}
		}
	}
	return AppInfo{Name: "Linux Desktop"}, nil
}

func (d *LinuxDriver) CaptureFrame(ctx context.Context, maxDim int) (ScreenFrame, error) {
	if maxDim <= 0 {
		maxDim = 1280
	}
	tmpFile, err := os.CreateTemp("", "notype-cap-*.png")
	if err != nil {
		return ScreenFrame{}, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	var cmd *exec.Cmd
	if d.wayland {
		if _, err := exec.LookPath("grim"); err == nil {
			cmd = exec.CommandContext(ctx, "grim", tmpPath)
		}
	}
	if cmd == nil {
		if _, err := exec.LookPath("scrot"); err == nil {
			cmd = exec.CommandContext(ctx, "scrot", "-o", tmpPath)
		} else if _, err := exec.LookPath("import"); err == nil {
			cmd = exec.CommandContext(ctx, "import", "-window", "root", tmpPath)
		} else {
			return ScreenFrame{}, fmt.Errorf("no Linux screenshot tool found (install grim for Wayland or scrot/imagemagick for X11)")
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return ScreenFrame{}, fmt.Errorf("capture failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return ScreenFrame{}, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return ScreenFrame{}, err
	}
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()

	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 72}); err != nil {
		return ScreenFrame{}, err
	}
	sum := sha256.Sum256(jpegBuf.Bytes())
	hash := hex.EncodeToString(sum[:8])

	d.mu.Lock()
	changed := hash != d.lastHash
	d.lastHash = hash
	d.mu.Unlock()

	return ScreenFrame{
		Width:       width,
		Height:      height,
		ImageWidth:  width,
		ImageHeight: height,
		Scale:       1.0,
		Hash:        hash,
		Changed:     changed,
		JPEGBASE64:  base64.StdEncoding.EncodeToString(jpegBuf.Bytes()),
		CapturedMs:  time.Now().UnixMilli(),
	}, nil
}

func (d *LinuxDriver) InspectAX(ctx context.Context, pid int, maxElements int) ([]AXElement, error) {
	// AT-SPI2 helper can be plugged in later; returning nil lets JEV box / VLM fallback seamlessly.
	return nil, nil
}

func (d *LinuxDriver) InspectOCR(ctx context.Context, maxElements int) ([]AXElement, error) {
	return nil, nil
}

func (d *LinuxDriver) PerformAX(ctx context.Context, pid int, elementID string, action string, value string) error {
	return fmt.Errorf("AT-SPI2 direct action unavailable for %s; use drive mode", elementID)
}

func (d *LinuxDriver) Click(ctx context.Context, x, y float64, button string, clicks int) error {
	if clicks <= 0 {
		clicks = 1
	}
	btn := "1"
	if strings.EqualFold(button, "right") {
		btn = "3"
	}
	if d.wayland {
		if _, err := exec.LookPath("ydotool"); err == nil {
			_ = exec.CommandContext(ctx, "ydotool", "mousemove", "--absolute", strconv.Itoa(int(x)), strconv.Itoa(int(y))).Run()
			code := "0xC0"
			if btn == "3" {
				code = "0xC1"
			}
			for i := 0; i < clicks; i++ {
				if err := exec.CommandContext(ctx, "ydotool", "click", code).Run(); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return exec.CommandContext(ctx, "xdotool", "mousemove", strconv.Itoa(int(x)), strconv.Itoa(int(y)), "click", "--repeat", strconv.Itoa(clicks), btn).Run()
}

func (d *LinuxDriver) TypeText(ctx context.Context, text string) error {
	if d.wayland {
		if _, err := exec.LookPath("wtype"); err == nil {
			return exec.CommandContext(ctx, "wtype", text).Run()
		}
		if _, err := exec.LookPath("ydotool"); err == nil {
			return exec.CommandContext(ctx, "ydotool", "type", text).Run()
		}
	}
	return exec.CommandContext(ctx, "xdotool", "type", "--clearmodifiers", "--delay", "12", text).Run()
}

func (d *LinuxDriver) PressKey(ctx context.Context, combo string) error {
	xcombo := mapLinuxKeyCombo(combo)
	return exec.CommandContext(ctx, "xdotool", "key", "--clearmodifiers", xcombo).Run()
}

func (d *LinuxDriver) Scroll(ctx context.Context, dx, dy int, x, y float64) error {
	if x > 0 || y > 0 {
		_ = exec.CommandContext(ctx, "xdotool", "mousemove", strconv.Itoa(int(x)), strconv.Itoa(int(y))).Run()
	}
	if dy != 0 {
		btn := "4" // scroll up
		if dy < 0 {
			btn = "5" // scroll down
		}
		steps := absInt(dy) / 100
		if steps < 1 {
			steps = 1
		}
		return exec.CommandContext(ctx, "xdotool", "click", "--repeat", strconv.Itoa(steps), btn).Run()
	}
	return nil
}

func (d *LinuxDriver) OpenApp(ctx context.Context, name string) error {
	if _, err := exec.LookPath("gtk-launch"); err == nil {
		if err := exec.CommandContext(ctx, "gtk-launch", name).Start(); err == nil {
			return nil
		}
	}
	return exec.CommandContext(ctx, "xdg-open", name).Start()
}

func (d *LinuxDriver) ReleaseModifiers(ctx context.Context) error {
	if !d.wayland {
		if _, err := exec.LookPath("xdotool"); err == nil {
			_ = exec.CommandContext(ctx, "xdotool", "keyup", "Shift_L", "Shift_R", "Control_L", "Control_R", "Alt_L", "Alt_R", "Super_L", "Super_R").Run()
		}
	}
	return nil
}

func (d *LinuxDriver) Close() error {
	return nil
}

func mapLinuxKeyCombo(combo string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(combo)), "+")
	mapped := make([]string, 0, len(parts))
	for _, p := range parts {
		switch strings.TrimSpace(p) {
		case "cmd", "win", "super":
			mapped = append(mapped, "Super_L")
		case "ctrl", "control":
			mapped = append(mapped, "ctrl")
		case "alt", "option":
			mapped = append(mapped, "alt")
		case "shift":
			mapped = append(mapped, "shift")
		case "return", "enter":
			mapped = append(mapped, "Return")
		case "escape", "esc":
			mapped = append(mapped, "Escape")
		case "backspace":
			mapped = append(mapped, "BackSpace")
		case "delete", "del":
			mapped = append(mapped, "Delete")
		case "tab":
			mapped = append(mapped, "Tab")
		case "space":
			mapped = append(mapped, "space")
		case "left":
			mapped = append(mapped, "Left")
		case "right":
			mapped = append(mapped, "Right")
		case "up":
			mapped = append(mapped, "Up")
		case "down":
			mapped = append(mapped, "Down")
		default:
			mapped = append(mapped, strings.TrimSpace(p))
		}
	}
	return strings.Join(mapped, "+")
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
