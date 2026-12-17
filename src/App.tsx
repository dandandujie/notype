import React, { useEffect, useRef, useState } from "react";
import {
  service,
  events,
  type AppState,
  type Config,
  type ConfirmationRequest,
  type MemoryFileMeta,
  type StepEvent,
} from "./mygo";

const MODES = [
  { id: "dry-run", label: "Dry-run", desc: "仅在屏幕上画框预览，不注入任何键鼠操作" },
  { id: "background", label: "Background", desc: "优先后台 AX 控件直达，不抢占你的鼠标指针" },
  { id: "drive", label: "Drive", desc: "直接接管键鼠执行多步复杂操作" },
  { id: "guide", label: "Guide", desc: "仅圈选并给出指引卡片，绝不点击" },
] as const;

// Encode mono Float32 PCM chunks into a 16-bit 16kHz WAV base64 string for local Whisper.
function encodeWavBase64(chunks: Float32Array[], sampleRate: number): string {
  const totalLen = chunks.reduce((acc, c) => acc + c.length, 0);
  const ratio = sampleRate / 16000;
  const outLen = Math.max(1, Math.floor(totalLen / ratio));
  const buffer = new ArrayBuffer(44 + outLen * 2);
  const view = new DataView(buffer);
  const writeStr = (off: number, s: string) => {
    for (let i = 0; i < s.length; i++) view.setUint8(off + i, s.charCodeAt(i));
  };
  writeStr(0, "RIFF");
  view.setUint32(4, 36 + outLen * 2, true);
  writeStr(8, "WAVE");
  writeStr(12, "fmt ");
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);
  view.setUint16(22, 1, true);
  view.setUint32(24, 16000, true);
  view.setUint32(28, 32000, true);
  view.setUint16(32, 2, true);
  view.setUint16(34, 16, true);
  writeStr(36, "data");
  view.setUint32(40, outLen * 2, true);

  const flat = new Float32Array(totalLen);
  let pos = 0;
  for (const c of chunks) {
    flat.set(c, pos);
    pos += c.length;
  }
  for (let i = 0; i < outLen; i++) {
    const sample = Math.max(-1, Math.min(1, flat[Math.min(flat.length - 1, Math.floor(i * ratio))]));
    view.setInt16(44 + i * 2, sample < 0 ? sample * 0x8000 : sample * 0x7fff, true);
  }
  const bytes = new Uint8Array(buffer);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin);
}

export const App: React.FC = () => {
  const [state, setState] = useState<AppState | null>(null);
  const [prompt, setPrompt] = useState("");
  const [steps, setSteps] = useState<StepEvent[]>([]);
  const [confirmReq, setConfirmReq] = useState<ConfirmationRequest | null>(null);
  const [activeTab, setActiveTab] = useState<"control" | "memory" | "settings">("control");
  const [jevPing, setJevPing] = useState<string>("");
  const [voiceStatus, setVoiceStatus] = useState<string>("");
  const [voiceLevel, setVoiceLevel] = useState<number>(0);
  const [listening, setListening] = useState(false);
  const [busy, setBusy] = useState(false);
  const [pacingText, setPacingText] = useState<string>("");

  // Encrypted local VFS memory editor state
  const [memoryFiles, setMemoryFiles] = useState<MemoryFileMeta[]>([]);
  const [selectedMemPath, setSelectedMemPath] = useState<string>("memory.md");
  const [memoryDraft, setMemoryDraft] = useState<string>("");
  const [memorySavedMsg, setMemorySavedMsg] = useState<string>("");

  // Settings form state
  const [cfgDraft, setCfgDraft] = useState<Config | null>(null);
  const [orKey, setOrKey] = useState("");
  const [tsKey, setTsKey] = useState("");
  const [geminiKey, setGeminiKey] = useState("");
  const [planKey, setPlanKey] = useState("");

  // Cross-platform WebAudio recording + TipTour-style pause detector refs
  const audioCtxRef = useRef<AudioContext | null>(null);
  const streamRef = useRef<MediaStream | null>(null);
  const chunksRef = useRef<Float32Array[]>([]);
  const speechSamplesRef = useRef<number>(0);
  const lastSpeechAtRef = useRef<number>(0);
  const stoppingVoiceRef = useRef<boolean>(false);

  const refresh = async () => {
    try {
      const s = await service.GetState();
      setState(s);
      setCfgDraft(s.config);
      setBusy(s.running);
    } catch {
      // ignore initial boot race
    }
  };

  useEffect(() => {
    refresh();
    const offStep = events.onStep((ev) => {
      setSteps((prev) => [ev, ...prev].slice(0, 30));
      if (ev.action === "pacing" && ev.status === "pacing") {
        setPacingText(ev.detail);
      } else if (ev.action === "pacing" || ev.status === "done" || ev.status === "blocked") {
        setPacingText("");
      }
    });
    const offConfirm = events.onConfirm((req) => {
      setConfirmReq(req);
    });
    const offDone = events.onRunDone(() => {
      setBusy(false);
      setConfirmReq(null);
      setPacingText("");
      refresh();
    });
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        service.CancelClickPacing().catch(() => {});
        service.RecordEscape().catch(() => {});
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      offStep();
      offConfirm();
      offDone();
      window.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  const handleRun = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const text = prompt.trim();
    if (!text || busy) return;
    setBusy(true);
    setPrompt("");
    setSteps([]);
    try {
      await service.RunCommand(text);
    } finally {
      setBusy(false);
    }
  };

  const stopAndTranscribe = async () => {
    if (stoppingVoiceRef.current) return;
    stoppingVoiceRef.current = true;
    setListening(false);
    setVoiceLevel(0);

    const ctx = audioCtxRef.current;
    const sampleRate = ctx?.sampleRate ?? 48000;
    streamRef.current?.getTracks().forEach((t) => t.stop());
    await ctx?.close();
    audioCtxRef.current = null;
    streamRef.current = null;

    const recorded = chunksRef.current;
    chunksRef.current = [];
    stoppingVoiceRef.current = false;
    if (recorded.length === 0) return;

    setVoiceStatus("本地 Whisper 转写中…");
    try {
      const wavB64 = encodeWavBase64(recorded, sampleRate);
      const res = await service.TranscribeAndRun(wavB64, true);
      setVoiceStatus(res.transcript ? `语音指令：${res.transcript}` : "未识别到语音");
    } catch (err) {
      setVoiceStatus(`语音失败：${String(err)}`);
    }
  };

  const toggleVoice = async () => {
    if (listening) {
      await stopAndTranscribe();
      return;
    }

    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const ctx = new AudioContext();
      const source = ctx.createMediaStreamSource(stream);
      const proc = ctx.createScriptProcessor(4096, 1, 1);
      chunksRef.current = [];
      speechSamplesRef.current = 0;
      lastSpeechAtRef.current = 0;

      // TipTour CommandPauseDetector rhythm: RMS >= 0.012 for >= 3 frames, then 0.55s silence -> auto-submit
      proc.onaudioprocess = (ev) => {
        const buf = new Float32Array(ev.inputBuffer.getChannelData(0));
        chunksRef.current.push(buf);
        let sum = 0;
        for (let i = 0; i < buf.length; i++) sum += buf[i] * buf[i];
        const rms = Math.sqrt(sum / buf.length);
        setVoiceLevel(Math.min(1, rms * 10));

        const nowSec = performance.now() / 1000;
        if (rms >= 0.012) {
          speechSamplesRef.current += 1;
          lastSpeechAtRef.current = nowSec;
        } else if (
          speechSamplesRef.current >= 3 &&
          lastSpeechAtRef.current > 0 &&
          nowSec - lastSpeechAtRef.current >= 0.65
        ) {
          stopAndTranscribe().catch(() => {});
        }
      };

      source.connect(proc);
      proc.connect(ctx.destination);
      audioCtxRef.current = ctx;
      streamRef.current = stream;
      setListening(true);
      setVoiceStatus("正在聆听 · 说完停顿自动发送");
    } catch (err) {
      setVoiceStatus(`麦克风不可用：${String(err)}`);
    }
  };

  const handleStop = async () => {
    await service.Stop();
    setBusy(false);
    setConfirmReq(null);
  };

  const handleMode = async (mode: string) => {
    await service.SetMode(mode);
    await refresh();
  };

  const handleConfirm = async (approved: boolean) => {
    if (!confirmReq) return;
    await service.ConfirmAction(confirmReq.id, approved);
    setConfirmReq(null);
  };

  const openMemoryTab = async () => {
    setActiveTab("memory");
    setMemorySavedMsg("");
    try {
      const list = (await service.ListMemoryFiles()) ?? [];
      setMemoryFiles(list);
      const target = list.find((f) => f.path === selectedMemPath)?.path || list[0]?.path || "memory.md";
      setSelectedMemPath(target);
      const content = await service.ReadMemoryFile(target);
      setMemoryDraft(content || "");
    } catch {
      // ignore
    }
  };

  const selectMemoryFile = async (path: string) => {
    setSelectedMemPath(path);
    setMemorySavedMsg("");
    try {
      const content = await service.ReadMemoryFile(path);
      setMemoryDraft(content || "");
    } catch {
      setMemoryDraft("");
    }
  };

  const handleSaveMemory = async () => {
    await service.WriteMemoryFile(selectedMemPath, memoryDraft);
    const list = (await service.ListMemoryFiles()) ?? [];
    setMemoryFiles(list);
    setMemorySavedMsg("已 AES-256-GCM 加密写入本地 VFS");
  };

  const handleCancelPacing = async () => {
    await service.CancelClickPacing();
    setPacingText("");
  };

  const handleSaveSettings = async () => {
    if (!cfgDraft) return;
    await service.SaveConfig(cfgDraft);
    if (orKey || tsKey || geminiKey || planKey) {
      await service.SaveSecrets({
        openrouterApiKey: orKey,
        typesafeApiKey: tsKey,
        geminiApiKey: geminiKey,
        plannerApiKey: planKey,
      });
      setOrKey("");
      setTsKey("");
      setGeminiKey("");
      setPlanKey("");
    }
    await refresh();
    setActiveTab("control");
  };

  const handleTestJEV = async () => {
    setJevPing("测试中…");
    const res = await service.TestJEV();
    setJevPing(res.ok ? `✓ ${res.message}` : `✕ ${res.message}`);
  };

  const mode = state?.config.mode ?? "background";
  const activeModeObj = MODES.find((m) => m.id === mode) ?? MODES[1];
  const perms = state?.permissions;
  const osLabel = state?.platform || "Desktop";
  const missingPerms = Boolean(perms && (!perms.screenRecording || !perms.accessibility));
  const missingKeys = Boolean(state && !state.hasJevKey && !state.hasPlanKey);

  const statusLabel = listening
    ? "Listening"
    : busy
      ? "Thinking"
      : missingPerms
        ? "需要授权"
        : "Ready";
  const statusDotClass = listening
    ? "listening"
    : busy
      ? "thinking"
      : missingPerms
        ? "warn"
        : "";

  const activeRouteSummary = state?.config.jevProvider === "disabled"
    ? `Tier 0 语法 + ${state.config.plannerModel}`
    : `${state?.config.jevModel || "typesafe/jev-1.14"} (文本优先) → ${state?.config.plannerModel || "gemini-2.5-flash-lite"}`;

  return (
    <div className="panel">
      {/* Header aligned with Freefall Popover & TipTour CompanionPanel */}
      <header className="titlebar">
        <div className="brand">
          <div className="brand-mark">N</div>
          <span className="brand-name">NoType</span>
          <span className="status-chip">
            <span className={`status-dot ${statusDotClass}`} />
            {statusLabel}
          </span>
        </div>
        <div className="titlebar-actions">
          <span className="front-app" title={state?.frontApp.bundleId}>
            {state?.frontApp.name || osLabel}
          </span>
          <button
            className="icon-btn"
            onClick={() => (activeTab === "memory" ? setActiveTab("control") : openMemoryTab())}
          >
            {activeTab === "memory" ? "返回" : "记忆"}
          </button>
          <button
            className="icon-btn"
            onClick={() => setActiveTab((v) => (v === "settings" ? "control" : "settings"))}
          >
            {activeTab === "settings" ? "返回" : "设置"}
          </button>
        </div>
      </header>

      <div className="hairline" />

      {/* Freefall-style Transparency Strip: always tells user what model route is active */}
      <div className="sending-strip">
        <div className="sending-left" title={activeRouteSummary}>
          <span className="sending-dot" />
          <span>{activeRouteSummary}</span>
        </div>
        <span className="os-pill">{osLabel}</span>
      </div>

      <div className="hairline" />

      {/* TipTour / Freefall Inline Setup Card when permissions or API keys are missing */}
      {activeTab === "control" && (missingPerms || missingKeys) && (
        <div className="offer-card">
          <div className="offer-head">
            <span>{missingPerms ? "Step 1 · 授予系统控屏权限" : "Step 2 · 配置轻量模型 / JEV Key"}</span>
            <span>{missingPerms ? "1 / 2" : "2 / 2"}</span>
          </div>
          <div className="offer-desc">
            {missingPerms
              ? "NoType 需要屏幕录制与辅助功能权限来读取控件树并后台操作（不上传密码框）。"
              : "当前仅可使用 Tier 0 本地免费语法（滚动/切标签/打开应用）。配置 OpenRouter 或 TypeSafe Key 即可解锁 50ms JEV 控屏。"}
          </div>
          <div className="offer-actions">
            {missingPerms ? (
              <>
                {!perms?.screenRecording && (
                  <button className="btn-primary" onClick={() => service.OpenPermissionPane("screen")}>
                    打开屏幕录制
                  </button>
                )}
                {!perms?.accessibility && (
                  <button className="btn-secondary" onClick={() => service.OpenPermissionPane("accessibility")}>
                    打开辅助功能
                  </button>
                )}
              </>
            ) : (
              <button className="btn-primary" onClick={() => setActiveTab("settings")}>
                前往配置 Key
              </button>
            )}
          </div>
        </div>
      )}

      {activeTab === "memory" ? (
        <div className="memory-pane">
          <div className="memory-meta">
            <span>本地 AES-256-GCM 加密 VFS（Skydive 记忆层）</span>
            <span>{memoryFiles.find((f) => f.path === selectedMemPath)?.sizeBytes ?? 0} B</span>
          </div>
          <div className="memory-tabs">
            {(memoryFiles.length > 0
              ? memoryFiles.map((f) => f.path)
              : ["memory.md", "preferences.md", "notes.md"]
            ).map((p) => (
              <button
                key={p}
                className={`memory-tab ${selectedMemPath === p ? "active" : ""}`}
                onClick={() => selectMemoryFile(p)}
              >
                {p}
              </button>
            ))}
          </div>
          <textarea
            className="memory-editor"
            value={memoryDraft}
            onChange={(e) => setMemoryDraft(e.target.value)}
            placeholder="记录跨会话常用工作流、个人偏好或应用快捷键，Planner 会自动加密注入上下文…"
          />
          <div className="settings-footer">
            <span className="ping-result">{memorySavedMsg}</span>
            <button className="btn-primary" onClick={handleSaveMemory}>
              加密保存
            </button>
          </div>
        </div>
      ) : activeTab === "settings" && cfgDraft ? (
        <div className="settings-pane">
          <div className="field">
            <label>Tier 1 决策引擎（System One · Gemini Decision 2 / JEV 1.14）</label>
            <select
              value={
                cfgDraft.jevProvider === "gemini"
                  ? "gemini"
                  : cfgDraft.jevProvider === "openrouter" && cfgDraft.jevModel.includes("gemini-decision")
                    ? "openrouter-gemini"
                    : cfgDraft.jevProvider
              }
              onChange={(e) => {
                const v = e.target.value;
                if (v === "gemini") {
                  setCfgDraft({
                    ...cfgDraft,
                    jevProvider: "gemini",
                    jevBaseUrl: "https://generativelanguage.googleapis.com/v1beta/decisions",
                    jevModel: "gemini-decision-2",
                  });
                } else if (v === "openrouter-gemini") {
                  setCfgDraft({
                    ...cfgDraft,
                    jevProvider: "openrouter",
                    jevBaseUrl: "https://openrouter.ai/api/v1/decisions",
                    jevModel: "google/gemini-decision-2",
                  });
                } else if (v === "openrouter") {
                  setCfgDraft({
                    ...cfgDraft,
                    jevProvider: "openrouter",
                    jevBaseUrl: "https://openrouter.ai/api/v1/decisions",
                    jevModel: "typesafe/jev-1.14",
                  });
                } else if (v === "typesafe") {
                  setCfgDraft({
                    ...cfgDraft,
                    jevProvider: "typesafe",
                    jevBaseUrl: "https://openrouter.ai/api/v1/systemone",
                    jevModel: "jev-latest",
                  });
                } else {
                  setCfgDraft({ ...cfgDraft, jevProvider: "disabled" });
                }
              }}
            >
              <option value="gemini">Google AI Studio · Gemini Decision 2（有免费额度 · 高精度）</option>
              <option value="openrouter-gemini">OpenRouter · google/gemini-decision-2（高精度决策）</option>
              <option value="openrouter">OpenRouter · typesafe/jev-1.14（50ms + Visual Box）</option>
              <option value="typesafe">TypeSafe 直连 · jev-latest（50ms + Visual Box）</option>
              <option value="disabled">关闭 Tier 1 决策（仅本地语法 + Planner）</option>
            </select>
          </div>

          <div className="field">
            <label>Decision 模型 ID（可填 gemini-decision-2 / google/gemini-decision-2 / typesafe/jev-1.14）</label>
            <input
              value={cfgDraft.jevModel}
              onChange={(e) => setCfgDraft({ ...cfgDraft, jevModel: e.target.value })}
              placeholder="gemini-decision-2"
            />
          </div>

          <div className="field">
            <label>Google AI Studio Gemini API Key（直连 Gemini Decision 2，支持免费额度）</label>
            <input
              type="password"
              placeholder={state?.hasJevKey ? "已安全保存（留空不修改）" : "AIza..."}
              value={geminiKey}
              onChange={(e) => setGeminiKey(e.target.value)}
            />
          </div>

          <div className="field">
            <label>OpenRouter API Key（存入系统安全密钥库）</label>
            <input
              type="password"
              placeholder={state?.hasJevKey ? "已安全保存（留空不修改）" : "sk-or-v1-..."}
              value={orKey}
              onChange={(e) => setOrKey(e.target.value)}
            />
          </div>

          <div className="field">
            <label>TypeSafe API Key（可选，直连 TypeSafe 时使用）</label>
            <input
              type="password"
              placeholder="ts_..."
              value={tsKey}
              onChange={(e) => setTsKey(e.target.value)}
            />
          </div>

          <div className="field">
            <label>Tier 2 轻量流式 Planner 模型</label>
            <input
              value={cfgDraft.plannerModel}
              onChange={(e) =>
                setCfgDraft({ ...cfgDraft, plannerModel: e.target.value })
              }
              placeholder="google/gemini-2.5-flash-lite"
            />
          </div>

          <div className="field">
            <label>Planner Endpoint（兼容 OpenRouter / Qwen / Ollama）</label>
            <input
              value={cfgDraft.plannerBaseUrl}
              onChange={(e) =>
                setCfgDraft({ ...cfgDraft, plannerBaseUrl: e.target.value })
              }
            />
          </div>

          <div className="field">
            <label>本地 Whisper 地址（仅允许本机回环 127.0.0.1）</label>
            <input
              value={cfgDraft.voiceWhisperUrl ?? ""}
              onChange={(e) =>
                setCfgDraft({ ...cfgDraft, voiceWhisperUrl: e.target.value })
              }
              placeholder="127.0.0.1:8178/v1/audio/transcriptions"
            />
          </div>

          <div className="field">
            <label>独立 Planner API Key（留空则复用 OpenRouter Key）</label>
            <input
              type="password"
              placeholder="可选"
              value={planKey}
              onChange={(e) => setPlanKey(e.target.value)}
            />
          </div>

          <div className="field">
            <label>ClickPacing 点击复核倒计时（Drive 模式点击前留出取消窗口）</label>
            <select
              value={cfgDraft.clickPacingMs ?? 800}
              onChange={(e) =>
                setCfgDraft({ ...cfgDraft, clickPacingMs: Number(e.target.value) })
              }
            >
              <option value={0}>关闭（0ms · 立即点击）</option>
              <option value={500}>快速（500ms 倒计时）</option>
              <option value={800}>推荐（800ms · Skydive 默认）</option>
              <option value={1200}>稳健（1200ms 倒计时）</option>
            </select>
          </div>

          <div className="field">
            <label style={{ display: "flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
              <input
                type="checkbox"
                checked={Boolean(cfgDraft.privateCapture)}
                onChange={(e) =>
                  setCfgDraft({ ...cfgDraft, privateCapture: e.target.checked })
                }
              />
              <span>单应用私密截屏（发送前将前台应用以外的像素全部涂黑）</span>
            </label>
          </div>

          <div className="field">
            <label style={{ display: "flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
              <input
                type="checkbox"
                checked={cfgDraft.multiDisplay !== false}
                onChange={(e) =>
                  setCfgDraft({ ...cfgDraft, multiDisplay: e.target.checked })
                }
              />
              <span>多显示器拼接（主屏全分辨率置顶 + 副屏缩略图条置底）</span>
            </label>
          </div>

          <div className="settings-footer">
            <button className="btn-secondary" onClick={handleTestJEV}>
              测试 JEV 连通
            </button>
            <button className="btn-primary" onClick={handleSaveSettings}>
              保存配置
            </button>
          </div>
          {jevPing && <div className="ping-result">{jevPing}</div>}
        </div>
      ) : (
        <>
          <div className="composer-wrap">
            <form className="command-box" onSubmit={handleRun}>
              <button
                type="button"
                className={`voice-orb-btn ${listening ? "listening" : ""}`}
                onClick={toggleVoice}
                title={listening ? "点击立即发送语音" : "点击开始语音控屏（说完停顿自动发送）"}
                disabled={busy}
              >
                {listening ? "■" : "●"}
              </button>
              <input
                className="command-input"
                value={prompt}
                onChange={(e) => setPrompt(e.target.value)}
                placeholder="说一句话或输入控屏指令，如：点击导出 / 向下滚…"
                disabled={busy}
              />
              {busy ? (
                <button type="button" className="btn-stop" onClick={handleStop}>
                  急停
                </button>
              ) : (
                <button type="submit" className="btn-run">
                  执行
                </button>
              )}
            </form>

            {(listening || voiceStatus) && (
              <div className="voice-ribbon">
                {listening && (
                  <div className="voice-meter">
                    <div
                      className="voice-meter-fill"
                      style={{ width: `${Math.max(8, Math.round(voiceLevel * 100))}%` }}
                    />
                  </div>
                )}
                <span>{voiceStatus}</span>
              </div>
            )}

            <div className="mode-bar">
              {MODES.map((m) => (
                <button
                  key={m.id}
                  className={`mode-chip ${mode === m.id ? "selected" : ""}`}
                  onClick={() => handleMode(m.id)}
                  title={m.desc}
                >
                  {m.label}
                </button>
              ))}
            </div>
            <div className="mode-hint">
              <span>{activeModeObj.desc}</span>
            </div>
          </div>

          {pacingText && (
            <div className="pacing-banner">
              <span>⏱ {pacingText}</span>
              <button className="btn-stop" onClick={handleCancelPacing}>
                取消点击
              </button>
            </div>
          )}

          {confirmReq && (
            <div className="confirm-card">
              <div className="confirm-title">安全闸确认 · {confirmReq.appName}</div>
              <div className="confirm-reason">{confirmReq.reason}</div>
              <code className="confirm-cmd">{confirmReq.command}</code>
              <div className="confirm-actions">
                <button className="btn-stop" onClick={() => handleConfirm(false)}>
                  拒绝
                </button>
                <button className="btn-primary" onClick={() => handleConfirm(true)}>
                  允许执行
                </button>
              </div>
            </div>
          )}

          <div className="hairline" />

          <div className="feed">
            {steps.length > 0 && (
              <section>
                <div className="section-title">
                  <span>实时执行流</span>
                  <span>{steps.length} 步</span>
                </div>
                {steps.map((s, idx) => (
                  <div key={idx} className={`step-row status-${s.status}`}>
                    <span className="tier-pill">{s.tier}</span>
                    <span className="step-detail">{s.detail}</span>
                    {s.latencyMs ? <span className="step-ms">{s.latencyMs}ms</span> : null}
                  </div>
                ))}
              </section>
            )}

            <section>
              <div className="section-title">
                <span>最近记录</span>
                <span>六时钟 & 成本</span>
              </div>
              {(state?.recentRuns ?? []).length === 0 ? (
                <div className="empty-hint">
                  试试输入 <code>向下滚</code>、<code>新建标签</code>（Tier 0 · 1ms · $0）或点击左侧蓝色光球开启本地语音控屏。
                </div>
              ) : (
                state?.recentRuns.map((r) => (
                  <div key={r.id} className="run-card">
                    <div className="run-head">
                      <span className="run-prompt">{r.prompt}</span>
                      <span className="run-tier">{r.tier}</span>
                    </div>
                    <div className="run-summary">{r.summary}</div>
                    <div className="run-metrics">
                      <span>总计 {r.clocks.totalMs}ms</span>
                      <span>推理 {r.clocks.inferenceMs}ms</span>
                      <span className="cost">${r.estimatedUsd.toFixed(6)}</span>
                    </div>
                  </div>
                ))
              )}
            </section>
          </div>
        </>
      )}

      <div className="hairline" />

      <footer className="panel-footer">
        <span>
          唤起 <span className="kbd">{state?.config.talkShortcut || "Ctrl+Space"}</span>
        </span>
        <span>
          急停 <span className="kbd">Esc ×2</span>
        </span>
      </footer>
    </div>
  );
};
