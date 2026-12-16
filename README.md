# NoType v2 — Open-Source Cross-Platform Skydive Agent

NoType v2 是 OpenAI **Skydive** 的开源跨端平替（**macOS / Windows / Linux**），基于 **Go 1.27 (`CGO_ENABLED=0`) + MyGo v0.8.3 + React 19** 构建，将多模态控屏架构拆分为 **4 层延迟梯度 + TypeSafe JEV 1.14 极速决策层**，在保持极低延迟与高精度的同时，把单次操作成本降至官方的零头。

## 核心架构

- **三端零 CGO 跨平台驱动 (`internal/native/`)**
  - **macOS (`driver_darwin.go` + `native/macdriver/main.swift`)**：ScreenCaptureKit 截屏 + Apple Vision 中英混合 OCR + AXUIElement 后台控屏 + CGEvent 键鼠注入。
  - **Windows (`driver_windows.go`)**：纯 Go Win32 DLL 调用（`user32.dll` / `gdi32.dll` / `kernel32.dll`），支持 BitBlt 截屏、Win32 控件枚举与密码框过滤、UTF-16 Unicode `SendInput` 键鼠输入。
  - **Linux (`driver_linux.go`)**：纯 Go 适配 X11（`xdotool` / `scrot`）与 Wayland（`grim` / `ydotool` / `wtype`）。
- **4 层极速决策管线 (`internal/brain/` + `internal/agent/`)**
  - **Tier 0 本地即时语法 (~1ms, \$0)**：OS 自适应快捷键（macOS `cmd` / Windows & Linux `ctrl`/`alt`）、滚动、切标签、打开应用、`再来一次`。
  - **Tier 1 TypeSafe JEV 1.14 (~50–70ms, \$0.042/M input, \$0 output)**：同时支持 OpenRouter Decisions API 与 TypeSafe SystemOne 原生协议；零图片 Token 候选打分优先，未命中自动回退 JEV `box` 视觉定位 + 目标连续性校验（`IoU >= 0.6`）。
  - **Tier 2 轻量流式 Planner**：兼容 OpenRouter / Gemini Flash Lite / Qwen / DeepSeek / Ollama，逐行 SSE 边生成边执行。
  - **Tier 3 安全闸 & 急停 (`internal/safety/`)**：代码级拦截密码管理器、密码输入框、高危 Shell / PowerShell 命令与 OS 高危快捷键（`cmd+q` / `alt+f4` / `shift+delete`），支持双击 `Esc` 急停。
- **跨端本地语音 & MCP 服务**
  - 前端 WebAudio 录音 + 本机回环 Whisper（仅允许 `127.0.0.1` / `::1`，禁止外发）与静音切分检测。
  - 内置零依赖 JSON-RPC 2.0 stdio MCP Server：`./bin/notype-darwin-arm64 mcp`。

## 快速构建

```bash
# 1. 运行全量单元测试与静态检查
make vet
make test

# 2. 编译 macOS / Windows / Linux 三端零 CGO 二进制
make build-all

# 3. 安装前端依赖并打包控制面板与透明 Overlay
npm install
npm run build:web
```
