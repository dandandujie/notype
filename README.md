# NoType v2 — 开源跨端 Skydive 语音/文本控屏 Agent

> **OpenAI Skydive 的开源跨端平替** · 支持 **macOS / Windows / Linux**  
> 基于 **Go 1.27 (`CGO_ENABLED=0`) + MyGo v0.8.3 + React 19**，搭配 **TypeSafe JEV 1.14** 与轻量多模态模型，延迟与操作质量对齐官方 Skydive，而单次控屏成本低至官方的零头。

---

## 为什么做 NoType v2？

官方 Skydive 体验惊艳，但受限于高昂订阅门槛（\$100–\$500/月且每周限额约 5 小时）、仅限 macOS 以及闭源黑盒模型。NoType v2 采用**四层延迟梯度架构**：能本地解决的不调云端，能用 50ms 决策模型解决的不调重型 VLM，能走系统无障碍控件直达的不抢鼠标指针。

| 维度 | 官方 Skydive | NoType v2（本项目） |
| :--- | :--- | :--- |
| **支持平台** | 仅 macOS（Windows 规划中） | **macOS + Windows + Linux**（零 CGO 单二进制） |
| **月度成本** | \$100–\$500/月（含额度限制） | **按量付费 / 免费额度 / 本地 \$0**（Gemini Decision 2 有免费额度、JEV \$0.042/M） |
| **响应延迟** | 全程云端多模态流式 | **Tier 0 ~1ms · Tier 1 Decision ~50–170ms · Tier 2 逐行流式** |
| **模型选择** | 绑定官方闭源模型 | **自由切换** Gemini Decision 2 / TypeSafe JEV 1.14 / Gemini Flash Lite / Qwen / Ollama |
| **语音隐私** | 上传云端处理 | **本机回环 Whisper**（强制仅允许 `127.0.0.1` / `::1`，禁止外发） |
| **生态扩展** | 封闭桌面应用 | 内置零依赖 **MCP Stdio Server**（`notype mcp`），可被 Claude / Cursor 调用 |

---

## 核心架构：四层延迟梯度

```text
语音（本机 Whisper + 停顿自动发送） / 文本指令
        │
        ▼
┌─────────────────────────────────────────────────────────────┐
│ Tier 0 · 本地即时语法 (~1ms · $0)                             │
│ 滚动 / 切标签 / 撤销复制 / 打开应用 / "再来一次"               │
│ 按 OS 自动映射快捷键 (macOS cmd vs Windows/Linux ctrl+alt)   │
└───────────────┬─────────────────────────────────────────────┘
                │ 未命中简单语法
                ▼
┌─────────────────────────────────────────────────────────────┐
│ Tier 1 · System One 极速决策（双引擎自由切换）                │
│ · Google Gemini Decision 2（直连 AI Studio 免费额度 / OR）   │
│ · TypeSafe JEV 1.14（~50ms + Visual Box 一步视觉框选）       │
│ 1) 零图片 Token 快车道：AX 控件树 + Vision OCR 候选直接打分    │
│ 2) JEV 模式支持 box 视觉定位；Gemini 模式未命中无缝回退 Tier 2 │
└───────────────┬─────────────────────────────────────────────┘
                │ 复杂多步任务
                ▼
┌─────────────────────────────────────────────────────────────┐
│ Tier 2 · 轻量流式 Planner (SSE 逐行边生成边执行)              │
│ 默认 google/gemini-2.5-flash-lite，兼容任意 OpenAI 协议/Ollama│
└───────────────┬─────────────────────────────────────────────┘
                │ 每步动作前强制经过代码级安全闸
                ▼
┌─────────────────────────────────────────────────────────────┐
│ Tier 3 · 代码级安全护栏 & 急停 (不可被 Prompt 绕过)            │
│ · 拦截密码管理器 & 密码输入框 (AXSecureTextField / ES_PASSWORD)│
│ · 拦截高危 Shell / PowerShell 命令 (rm -rf / curl|sh / iex)   │
│ · 高危快捷键 & 发送/支付/删除操作二次确认 · 双击 Esc 1秒急停    │
└─────────────────────────────────────────────────────────────┘
```

### Skydive 运行时工程对齐（P0 + P1 + P2）

- **AX 树精简 + 增量 Diff + Electron 主动唤醒**：采集前注入 `AXManualAccessibility` / `AXEnhancedUserInterface` 唤醒 VS Code/Slack/Chromium 控件树；裁剪空容器与离屏节点、IoU 去重 AX+OCR、`<=40%` 变动时仅发增量 Diff。
- **帧代际栅栏 (`DisplayFrameFence`) + 物理输入抢占 (`Shared Control`)**：模型推理途中若前台窗口/分辨率切换立即拦截过时点击；物理抢占或急停时跨三端自动释放所有修饰键与鼠标按键。
- **AES-256-GCM 加密本地 VFS 记忆层**：内置 `memory.md`、`preferences.md`、`notes.md`、`apps/<app>.md` 虚拟文件系统，支持 `note_read`/`note_write`/`note_append` 原语、控制面板在线编辑与 MCP 共享。
- **Drive 模式 `ClickPacing` 点击复核倒计时**：真实鼠标点击前展示 0.8s 动态倒计时取消条（可配置），支持 `Esc` / 一键取消，并在倒计时结束前二次校验窗口栅栏。
- **多显示器拼接 (`MultiDisplayComposition`)**：主屏全分辨率置顶保留 1:1 精确坐标，副屏自动缩放为底部缩略图条拼接，兼顾跨屏感知与低 Token 开销。

### 跨平台原生驱动（零 CGO）

- **macOS (`internal/native/driver_darwin.go` + `native/macdriver/main.swift`)**：ScreenCaptureKit 截屏 + Apple Vision 中英混合 OCR + AXUIElement 后台直达控件 + CGEvent 键鼠注入。
- **Windows (`internal/native/driver_windows.go`)**：纯 Go `syscall` 调用 Win32 `user32.dll` / `gdi32.dll` / `kernel32.dll`，支持 BitBlt 截屏、前景进程识别、`EnumChildWindows` 控件枚举与 UTF-16 Unicode `SendInput` 输入。
- **Linux (`internal/native/driver_linux.go`)**：纯 Go 自动适配 X11（`xdotool` / `scrot`）与 Wayland（`grim` / `ydotool` / `wtype`）。

---

## 四种执行模式

| 模式 | 行为 | 适用场景 |
| :--- | :--- | :--- |
| **Dry-run** | 仅在透明悬浮层上用虚线框标出目标，不注入任何键鼠事件 | 首次验证模型识别精度 |
| **Background**（默认） | 优先通过系统无障碍接口后台触发控件，不抢占鼠标指针 | 日常高频控屏操作 |
| **Drive** | 直接接管键鼠执行点击、输入、拖拽与多步流转 | 复杂跨应用自动化任务 |
| **Guide** | 仅在屏幕上画青蓝色脉动框与提示标签，绝不代点 | 软件教学与操作指引 |

---

## 快速开始

### 1. 直接下载 Release（推荐）

前往 [GitHub Releases](https://github.com/dandandujie/notype/releases) 下载对应平台包：
- **macOS (Apple Silicon)**：`notype-macos-arm64.zip`（内含 `NoType.app`，已集成 `notype-macdriver`）
- **Windows (x64)**：`notype-windows-amd64.zip`（内含 GUI 版 `NoType.exe` 与 CLI/MCP 版 `notype-cli.exe`）
- **Linux (x64)**：`notype-linux-amd64.tar.gz`

> **首次权限说明（macOS）**：打开应用后顶部引导卡会提示一键跳转授予 **屏幕录制** 与 **辅助功能** 权限；API Key 均通过系统密钥库（Keychain / Credential Manager / Secret Service）安全保存，不写入明文 `config.json`。

### 2. 配置模型与语音

点击控制面板右上角 **设置**：
- **零门槛 / 最高决策精度（推荐）**：选择 **Google AI Studio · Gemini Decision 2** 并填入 `GEMINI_API_KEY`（官方提供**免费额度**，付费 \$0.10/M 输入、\$0 输出，自动兼容无 `box` 原语路由）。
- **极致延迟 + 一步视觉定位**：填入 **OpenRouter API Key**，选择 `typesafe/jev-1.14`（~50ms + Visual Box）或 `google/gemini-decision-2`，并同时驱动 Tier 2 `google/gemini-2.5-flash-lite`。
- **全本地免费方案**：Planner Endpoint 指向本地 Ollama（例如 `127.0.0.1:11434/v1/chat/completions`），并启动本地 `whisper.cpp` 服务填入 `127.0.0.1:8178/v1/audio/transcriptions`。

### 3. 快捷键

- **唤起/隐藏控制面板**：macOS `Ctrl+Space` · Windows / Linux `Alt+Space`
- **紧急停止当前任务**：任意时刻 **双击 `Esc`**（1 秒内）或按下 `Cmd/Ctrl + Shift + Esc`

---

## 作为 MCP Server 使用

NoType 内置零依赖 JSON-RPC 2.0 Stdio MCP 服务端，提供 `notype_observe`、`notype_run`、`notype_stop`、`notype_note_read`、`notype_note_write` 五个工具，可直接接入 Claude Desktop / Cursor / Windsurf：

```json
{
  "mcpServers": {
    "notype": {
      "command": "/path/to/notype",
      "args": ["mcp"]
    }
  }
}
```

---

## 从源码构建与自动发布 Release

### 本地开发与测试

```bash
# 1. 安装前端依赖
npm install

# 2. 运行静态检查与全部 6 个包的单元测试
make vet
make test

# 3. 编译 macOS / Windows / Linux 三端独立二进制（已内嵌前端 dist）
make build-all

# 4. 启动本地开发模式（macOS）
make dev
```

### GitHub Actions 自动打包发布

仓库已内置两套工作流：
- `.github/workflows/ci.yml`：每次 Push / PR 自动执行前端打包、Go 单元测试与三端交叉编译校验。
- `.github/workflows/release.yml`：推送 `v*` 标签或手动触发 `workflow_dispatch`，自动在 `macos-15`、`windows-latest`、`ubuntu-latest` 三端原生构建并发布 GitHub Release（附带 `SHA256SUMS.txt`）：

```bash
git tag v2.0.0
git push origin v2.0.0
```

---

## 致谢与参考

NoType v2 的核心架构与界面设计参考并致敬以下优秀开源项目：
- [walidboulanouar/freefall](https://github.com/walidboulanouar/freefall)（四模式、双协议 JEV、跨平台快捷键与安全护栏、六时钟统计、Popover/Draw 设计）
- [milind-soni/tiptour-macos](https://github.com/milind-soni/tiptour-macos)（0–1000 控件编码、目标连续性 IoU 校验、语音停顿检测、CompanionPanel 与脉动检测覆盖层设计）
- [egoist/mygo](https://github.com/egoist/mygo)（零 CGO 跨平台 Go 桌面框架）

## License

MIT
