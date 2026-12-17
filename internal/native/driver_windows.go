//go:build windows

package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procSetCursorPos             = user32.NewProc("SetCursorPos")
	procSendInput                = user32.NewProc("SendInput")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindowEnabled          = user32.NewProc("IsWindowEnabled")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procSendMessageW             = user32.NewProc("SendMessageW")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")

	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
	procQueryFullProcessImageW   = kernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	smCXScreen = 0
	smCYScreen = 1
	srccopy    = 0x00CC0020

	inputMouse    = 0
	inputKeyboard = 1

	mouseEventLeftDown   = 0x0002
	mouseEventLeftUp     = 0x0004
	mouseEventRightDown  = 0x0008
	mouseEventRightUp    = 0x0010
	mouseEventWheel      = 0x0800
	mouseEventHWheel     = 0x01000
	keyEventKeyUp        = 0x0002
	keyEventUnicode      = 0x0004
	processQueryLimited  = 0x1000
	gwlStyle             = -16
	esPassword           = 0x0020
	bmClick              = 0x00F5
	wmSetText            = 0x000C
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// inputUnion matches the Win32 INPUT struct layout on 64-bit Windows (40 bytes).
type winInput struct {
	Type uint32
	_    uint32
	Mi   mouseInput
}

type winKeyInput struct {
	Type uint32
	_    uint32
	Ki   keybdInput
	_    [8]byte
}

// WindowsDriver implements native.Driver in pure Go (CGO_ENABLED=0) using Win32 APIs.
type WindowsDriver struct {
	mu       sync.Mutex
	lastHash string
	hwndMap  map[string]uintptr
}

// NewDefaultDriver returns the pure-Go Win32 driver on Windows.
func NewDefaultDriver() Driver {
	return &WindowsDriver{hwndMap: map[string]uintptr{}}
}

func (d *WindowsDriver) CheckPermissions(ctx context.Context) (PermissionsStatus, error) {
	return PermissionsStatus{
		ScreenRecording: true,
		Accessibility:   true,
		Microphone:      true,
	}, nil
}

func (d *WindowsDriver) OpenPermissionPane(pane string) error {
	target := "ms-settings:privacy"
	if pane == "microphone" {
		target = "ms-settings:privacy-microphone"
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}

func (d *WindowsDriver) FrontmostApp(ctx context.Context) (AppInfo, error) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return AppInfo{Name: "Desktop"}, nil
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	title := getWindowText(hwnd)
	exeName := queryProcessExeName(pid)
	name := exeName
	if name == "" {
		name = title
	}
	return AppInfo{
		Name:     name,
		BundleID: strings.ToLower(exeName),
		PID:      int(pid),
	}, nil
}

func getWindowText(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func getClassName(hwnd uintptr) string {
	buf := make([]uint16, 128)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func queryProcessExeName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(processQueryLimited, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 {
		return ""
	}
	full := syscall.UTF16ToString(buf[:size])
	return filepath.Base(full)
}

func (d *WindowsDriver) CaptureFrame(ctx context.Context, maxDim int) (ScreenFrame, error) {
	if maxDim <= 0 {
		maxDim = 1280
	}
	wRet, _, _ := procGetSystemMetrics.Call(smCXScreen)
	hRet, _, _ := procGetSystemMetrics.Call(smCYScreen)
	width, height := int(wRet), int(hRet)
	if width <= 0 || height <= 0 {
		return ScreenFrame{}, fmt.Errorf("failed to query Windows screen dimensions")
	}

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return ScreenFrame{}, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return ScreenFrame{}, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hBitmap, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(width), uintptr(height))
	if hBitmap == 0 {
		return ScreenFrame{}, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hBitmap)

	oldObj, _, _ := procSelectObject.Call(hdcMem, hBitmap)
	defer procSelectObject.Call(hdcMem, oldObj)

	procBitBlt.Call(hdcMem, 0, 0, uintptr(width), uintptr(height), hdcScreen, 0, 0, srccopy)

	hdr := bitmapInfoHeader{
		BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:    int32(width),
		BiHeight:   -int32(height), // top-down DIB
		BiPlanes:   1,
		BiBitCount: 32,
	}
	pixels := make([]byte, width*height*4)
	procGetDIBits.Call(
		hdcMem,
		hBitmap,
		0,
		uintptr(height),
		uintptr(unsafe.Pointer(&pixels[0])),
		uintptr(unsafe.Pointer(&hdr)),
		0,
	)

	// Downscale directly into an image.RGBA for fast JPEG encoding.
	outW, outH := width, height
	if width > maxDim || height > maxDim {
		if width >= height {
			outW = maxDim
			outH = int(float64(height) * float64(maxDim) / float64(width))
		} else {
			outH = maxDim
			outW = int(float64(width) * float64(maxDim) / float64(height))
		}
	}
	if outW < 1 {
		outW = 1
	}
	if outH < 1 {
		outH = 1
	}
	img := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < outH; y++ {
		srcY := y * height / outH
		rowOff := srcY * width * 4
		for x := 0; x < outW; x++ {
			srcX := x * width / outW
			off := rowOff + srcX*4
			// DIB is BGRA
			img.SetRGBA(x, y, color.RGBA{
				R: pixels[off+2],
				G: pixels[off+1],
				B: pixels[off+0],
				A: 255,
			})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 72}); err != nil {
		return ScreenFrame{}, err
	}
	sum := sha256.Sum256(buf.Bytes())
	hash := hex.EncodeToString(sum[:8])

	d.mu.Lock()
	changed := hash != d.lastHash
	d.lastHash = hash
	d.mu.Unlock()

	return ScreenFrame{
		Width:       width,
		Height:      height,
		ImageWidth:  outW,
		ImageHeight: outH,
		Scale:       1.0,
		Hash:        hash,
		Changed:     changed,
		JPEGBASE64:  base64.StdEncoding.EncodeToString(buf.Bytes()),
		CapturedMs:  time.Now().UnixMilli(),
	}, nil
}

func (d *WindowsDriver) InspectAX(ctx context.Context, pid int, maxElements int) ([]AXElement, error) {
	if maxElements <= 0 {
		maxElements = 80
	}
	root, _, _ := procGetForegroundWindow.Call()
	if root == 0 {
		return nil, nil
	}

	var elements []AXElement
	newMap := map[string]uintptr{}

	cb := syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		if len(elements) >= maxElements {
			return 0
		}
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		var rc winRect
		r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if r == 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
			return 1
		}
		cls := getClassName(hwnd)
		txt := getWindowText(hwnd)
		gwl := int32(gwlStyle)
		style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(gwl))
		isPwd := strings.EqualFold(cls, "Edit") && (style&esPassword) != 0
		if isPwd {
			txt = ""
		}
		en, _, _ := procIsWindowEnabled.Call(hwnd)
		id := fmt.Sprintf("win_%d", len(elements))
		role := cls
		if isPwd {
			role = "WinPasswordEdit"
		}
		elements = append(elements, AXElement{
			ID:      id,
			Source:  "ax",
			Role:    role,
			Title:   txt,
			Label:   cls,
			Secure:  isPwd,
			Enabled: en != 0,
			Bounds: Bounds{
				X: float64(rc.Left),
				Y: float64(rc.Top),
				W: float64(rc.Right - rc.Left),
				H: float64(rc.Bottom - rc.Top),
			},
		})
		newMap[id] = hwnd
		return 1
	})

	procEnumChildWindows.Call(root, cb, 0)

	d.mu.Lock()
	d.hwndMap = newMap
	d.mu.Unlock()
	return elements, nil
}

func (d *WindowsDriver) InspectOCR(ctx context.Context, maxElements int) ([]AXElement, error) {
	// Windows relies on Win32 control inspection + JEV box / VLM fallback unless external OCR is configured.
	return nil, nil
}

func (d *WindowsDriver) PerformAX(ctx context.Context, pid int, elementID string, action string, value string) error {
	d.mu.Lock()
	hwnd, ok := d.hwndMap[elementID]
	d.mu.Unlock()
	if !ok || hwnd == 0 {
		return fmt.Errorf("windows control %s not found in snapshot", elementID)
	}
	switch action {
	case "press":
		procPostMessageW.Call(hwnd, bmClick, 0, 0)
		return nil
	case "set_value":
		u16, err := syscall.UTF16PtrFromString(value)
		if err != nil {
			return err
		}
		procSendMessageW.Call(hwnd, wmSetText, 0, uintptr(unsafe.Pointer(u16)))
		return nil
	default:
		return fmt.Errorf("unsupported windows ax action: %s", action)
	}
}

func (d *WindowsDriver) Click(ctx context.Context, x, y float64, button string, clicks int) error {
	if clicks <= 0 {
		clicks = 1
	}
	procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
	downFlag, upFlag := uint32(mouseEventLeftDown), uint32(mouseEventLeftUp)
	if strings.EqualFold(button, "right") {
		downFlag, upFlag = mouseEventRightDown, mouseEventRightUp
	}
	for i := 0; i < clicks; i++ {
		inputs := [2]winInput{
			{Type: inputMouse, Mi: mouseInput{DwFlags: downFlag}},
			{Type: inputMouse, Mi: mouseInput{DwFlags: upFlag}},
		}
		procSendInput.Call(2, uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

func (d *WindowsDriver) TypeText(ctx context.Context, text string) error {
	encoded := utf16.Encode([]rune(text))
	inputs := make([]winKeyInput, 0, len(encoded)*2)
	for _, code := range encoded {
		inputs = append(inputs,
			winKeyInput{Type: inputKeyboard, Ki: keybdInput{WScan: code, DwFlags: keyEventUnicode}},
			winKeyInput{Type: inputKeyboard, Ki: keybdInput{WScan: code, DwFlags: keyEventUnicode | keyEventKeyUp}},
		)
	}
	if len(inputs) == 0 {
		return nil
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	return nil
}

func (d *WindowsDriver) PressKey(ctx context.Context, combo string) error {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(combo)), "+")
	var vks []uint16
	for _, p := range parts {
		if vk, ok := winVirtualKey(strings.TrimSpace(p)); ok {
			vks = append(vks, vk)
		}
	}
	if len(vks) == 0 {
		return fmt.Errorf("unknown Windows key combo: %s", combo)
	}
	inputs := make([]winKeyInput, 0, len(vks)*2)
	for _, vk := range vks {
		inputs = append(inputs, winKeyInput{Type: inputKeyboard, Ki: keybdInput{WVk: vk}})
	}
	for i := len(vks) - 1; i >= 0; i-- {
		inputs = append(inputs, winKeyInput{Type: inputKeyboard, Ki: keybdInput{WVk: vks[i], DwFlags: keyEventKeyUp}})
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	return nil
}

func (d *WindowsDriver) Scroll(ctx context.Context, dx, dy int, x, y float64) error {
	if x > 0 || y > 0 {
		procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
	}
	if dy != 0 {
		in := winInput{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventWheel, MouseData: uint32(int32(dy))}}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	}
	if dx != 0 {
		in := winInput{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventHWheel, MouseData: uint32(int32(dx))}}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	}
	return nil
}

func (d *WindowsDriver) OpenApp(ctx context.Context, name string) error {
	return exec.CommandContext(ctx, "cmd", "/c", "start", "", name).Start()
}

func (d *WindowsDriver) ReleaseModifiers(ctx context.Context) error {
	modVKs := []uint16{0x10, 0x11, 0x12, 0x5B, 0x5C} // Shift, Ctrl, Alt, LWin, RWin
	keyInputs := make([]winKeyInput, 0, len(modVKs))
	for _, vk := range modVKs {
		keyInputs = append(keyInputs, winKeyInput{Type: inputKeyboard, Ki: keybdInput{WVk: vk, DwFlags: keyEventKeyUp}})
	}
	procSendInput.Call(uintptr(len(keyInputs)), uintptr(unsafe.Pointer(&keyInputs[0])), unsafe.Sizeof(keyInputs[0]))

	mouseInputs := [2]winInput{
		{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftUp}},
		{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventRightUp}},
	}
	procSendInput.Call(2, uintptr(unsafe.Pointer(&mouseInputs[0])), unsafe.Sizeof(mouseInputs[0]))
	return nil
}

func (d *WindowsDriver) Close() error {
	return nil
}

func winVirtualKey(name string) (uint16, bool) {
	if len(name) == 1 {
		ch := name[0]
		if ch >= 'a' && ch <= 'z' {
			return uint16(ch - 'a' + 0x41), true
		}
		if ch >= '0' && ch <= '9' {
			return uint16(ch), true
		}
		switch ch {
		case '=':
			return 0xBB, true
		case '-':
			return 0xBD, true
		case '[':
			return 0xDB, true
		case ']':
			return 0xDD, true
		case '/':
			return 0xBF, true
		case '.':
			return 0xBE, true
		case ',':
			return 0xBC, true
		}
	}
	table := map[string]uint16{
		"ctrl": 0x11, "control": 0x11,
		"alt": 0x12, "option": 0x12,
		"shift": 0x10,
		"win": 0x5B, "cmd": 0x5B, "super": 0x5B,
		"return": 0x0D, "enter": 0x0D,
		"escape": 0x1B, "esc": 0x1B,
		"tab": 0x09, "space": 0x20,
		"backspace": 0x08, "delete": 0x2E, "del": 0x2E,
		"left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
		"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
		"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73,
		"f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77,
		"f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	}
	vk, ok := table[name]
	return vk, ok
}
