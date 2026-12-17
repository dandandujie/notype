package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

type rpcRequest struct {
	ID     int64          `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params,omitempty"`
}

type rpcResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// MacDriver communicates with the compiled Swift native daemon (notype-macdriver)
// over persistent JSONL stdin/stdout so Go stays CGO_ENABLED=0 with <5ms IPC latency.
type MacDriver struct {
	mu       sync.Mutex
	binPath  string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	scanner  *bufio.Scanner
	nextID   int64
	lastHash string
}

// NewMacDriver locates bin/notype-macdriver (or next to the running binary).
func NewMacDriver(binPath string) *MacDriver {
	if binPath == "" {
		binPath = findDriverBinary()
	}
	return &MacDriver{binPath: binPath}
}

func findDriverBinary() string {
	candidates := []string{
		"bin/notype-macdriver",
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "notype-macdriver"),
			filepath.Join(dir, "..", "Resources", "notype-macdriver"),
			filepath.Join(dir, "..", "bin", "notype-macdriver"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "bin/notype-macdriver"
}

func (d *MacDriver) ensureStarted() error {
	if d.cmd != nil && d.cmd.Process != nil && d.cmd.ProcessState == nil {
		return nil
	}
	if _, err := os.Stat(d.binPath); err != nil {
		return fmt.Errorf("macdriver binary not found at %s (run `make driver`): %w", d.binPath, err)
	}
	cmd := exec.Command(d.binPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	// Allow up to 16MB JSON lines for Retina JPEG frames.
	sc.Buffer(make([]byte, 256*1024), 16*1024*1024)
	d.cmd = cmd
	d.stdin = stdin
	d.scanner = sc
	return nil
}

func (d *MacDriver) call(ctx context.Context, method string, params map[string]any, out any) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.ensureStarted(); err != nil {
		return err
	}

	d.nextID++
	req := rpcRequest{
		ID:     d.nextID,
		Method: method,
		Params: params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if _, err := d.stdin.Write(payload); err != nil {
		d.resetLocked()
		return fmt.Errorf("write to macdriver: %w", err)
	}
	if !d.scanner.Scan() {
		err := d.scanner.Err()
		d.resetLocked()
		if err == nil {
			err = io.EOF
		}
		return fmt.Errorf("read from macdriver: %w", err)
	}
	var resp rpcResponse
	if err := json.Unmarshal(d.scanner.Bytes(), &resp); err != nil {
		return fmt.Errorf("decode macdriver response: %w", err)
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("unmarshal macdriver result: %w", err)
		}
	}
	return nil
}

func (d *MacDriver) resetLocked() {
	if d.stdin != nil {
		_ = d.stdin.Close()
		d.stdin = nil
	}
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_ = d.cmd.Wait()
	}
	d.cmd = nil
	d.scanner = nil
}

func (d *MacDriver) CheckPermissions(ctx context.Context) (PermissionsStatus, error) {
	var st PermissionsStatus
	err := d.call(ctx, "permissions", nil, &st)
	return st, err
}

func (d *MacDriver) OpenPermissionPane(pane string) error {
	var target string
	switch pane {
	case "screen":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	case "accessibility":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	case "microphone":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"
	default:
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy"
	}
	return exec.Command("open", target).Start()
}

func (d *MacDriver) FrontmostApp(ctx context.Context) (AppInfo, error) {
	var app AppInfo
	err := d.call(ctx, "frontmost", nil, &app)
	return app, err
}

func (d *MacDriver) CaptureFrame(ctx context.Context, maxDim int) (ScreenFrame, error) {
	if maxDim <= 0 {
		maxDim = 1280
	}
	var frame ScreenFrame
	err := d.call(ctx, "capture", map[string]any{"maxDim": maxDim}, &frame)
	if err != nil {
		return frame, err
	}
	frame.Changed = frame.Hash == "" || frame.Hash != d.lastHash
	d.lastHash = frame.Hash
	return frame, nil
}

// CaptureDisplays captures the primary display in full resolution and secondary displays as thumbnails.
func (d *MacDriver) CaptureDisplays(ctx context.Context, primaryMaxDim, secondaryMaxDim int) ([]DisplayFrame, error) {
	if primaryMaxDim <= 0 {
		primaryMaxDim = 1280
	}
	if secondaryMaxDim <= 0 {
		secondaryMaxDim = 420
	}
	var res struct {
		Displays []DisplayFrame `json:"displays"`
	}
	err := d.call(ctx, "capture_displays", map[string]any{
		"primaryMaxDim":   primaryMaxDim,
		"secondaryMaxDim": secondaryMaxDim,
	}, &res)
	if err != nil {
		return nil, err
	}
	return res.Displays, nil
}

func (d *MacDriver) InspectAX(ctx context.Context, pid int, maxElements int) ([]AXElement, error) {
	if maxElements <= 0 {
		maxElements = 80
	}
	var res struct {
		Elements []AXElement `json:"elements"`
	}
	err := d.call(ctx, "ax_tree", map[string]any{
		"pid":         pid,
		"maxElements": maxElements,
	}, &res)
	for i := range res.Elements {
		if res.Elements[i].Source == "" {
			res.Elements[i].Source = "ax"
		}
	}
	return res.Elements, err
}

func (d *MacDriver) InspectOCR(ctx context.Context, maxElements int) ([]AXElement, error) {
	if maxElements <= 0 {
		maxElements = 80
	}
	var res struct {
		Elements []AXElement `json:"elements"`
	}
	err := d.call(ctx, "ocr_scan", map[string]any{
		"maxElements": maxElements,
	}, &res)
	for i := range res.Elements {
		res.Elements[i].Source = "ocr"
	}
	return res.Elements, err
}

func (d *MacDriver) PerformAX(ctx context.Context, pid int, elementID string, action string, value string) error {
	return d.call(ctx, "ax_action", map[string]any{
		"pid":       pid,
		"elementId": elementID,
		"action":    action,
		"value":     value,
	}, nil)
}

func (d *MacDriver) Click(ctx context.Context, x, y float64, button string, clicks int) error {
	if button == "" {
		button = "left"
	}
	if clicks <= 0 {
		clicks = 1
	}
	return d.call(ctx, "click", map[string]any{
		"x":      x,
		"y":      y,
		"button": button,
		"clicks": clicks,
	}, nil)
}

func (d *MacDriver) TypeText(ctx context.Context, text string) error {
	return d.call(ctx, "type", map[string]any{"text": text}, nil)
}

func (d *MacDriver) PressKey(ctx context.Context, combo string) error {
	return d.call(ctx, "press", map[string]any{"combo": combo}, nil)
}

func (d *MacDriver) Scroll(ctx context.Context, dx, dy int, x, y float64) error {
	return d.call(ctx, "scroll", map[string]any{
		"dx": dx,
		"dy": dy,
		"x":  x,
		"y":  y,
	}, nil)
}

func (d *MacDriver) OpenApp(ctx context.Context, name string) error {
	return d.call(ctx, "open_app", map[string]any{"name": name}, nil)
}

func (d *MacDriver) ReleaseModifiers(ctx context.Context) error {
	return d.call(ctx, "release_modifiers", nil, nil)
}

func (d *MacDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resetLocked()
	return nil
}
