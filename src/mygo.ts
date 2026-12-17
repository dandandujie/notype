// Typed bridge matching mygo.Bind(Service) & mygo.NewEvent channels using mygo-runtime v0.8.3.

import { call, on } from "mygo-runtime";

export interface Config {
  platform?: string;
  mode: string;
  talkShortcut: string;
  jevProvider: string;
  jevModel: string;
  jevBaseUrl: string;
  jevRiskThreshold: number;
  jevBoxThreshold: number;
  plannerProvider: string;
  plannerModel: string;
  plannerBaseUrl: string;
  voiceWhisperUrl?: string;
  language: string;
  excludedBundleIds: string[];
  appNotes: Record<string, string>;
  privateCapture?: boolean;
  multiDisplay?: boolean;
  clickPacingMs?: number;
  confirmRisky: boolean;
  maxStepsPerRun: number;
}

export interface PermissionsStatus {
  screenRecording: boolean;
  accessibility: boolean;
  microphone: boolean;
}

export interface AppInfo {
  name: string;
  bundleId: string;
  pid: number;
}

export interface Clocks {
  captureMs: number;
  axMs: number;
  inferenceMs: number;
  firstCmdMs: number;
  executeMs: number;
  totalMs: number;
}

export interface RunRecord {
  id: string;
  timestamp: string;
  prompt: string;
  mode: string;
  appName: string;
  tier: string;
  model: string;
  status: string;
  summary: string;
  inputTokens: number;
  outputTokens: number;
  estimatedUsd: number;
  clocks: Clocks;
}

export interface AppState {
  platform: string;
  config: Config;
  permissions: PermissionsStatus;
  frontApp: AppInfo;
  running: boolean;
  hasJevKey: boolean;
  hasPlanKey: boolean;
  recentRuns: RunRecord[];
}

export interface StepEvent {
  runId: string;
  tier: string;
  action: string;
  detail: string;
  status: string;
  latencyMs?: number;
}

export interface ConfirmationRequest {
  id: string;
  command: string;
  reason: string;
  riskProb: number;
  appName: string;
}

export interface OverlayHighlight {
  x: number;
  y: number;
  w: number;
  h: number;
  label?: string;
  kind: string;
  confidence?: number;
}

export interface ClickPacingState {
  id: string;
  label: string;
  x: number;
  y: number;
  durationMs: number;
}

export interface OverlayState {
  active: boolean;
  mode: string;
  tier?: string;
  statusText?: string;
  highlights?: OverlayHighlight[];
  cursorX?: number;
  cursorY?: number;
  showCursor: boolean;
  pacing?: ClickPacingState;
}

export interface MemoryFileMeta {
  path: string;
  version: number;
  sizeBytes: number;
  updatedAt: string;
}

export interface JEVPingResult {
  ok: boolean;
  model: string;
  latencyMs: number;
  inputTokens: number;
  message: string;
}

export interface VoiceResult {
  transcript: string;
  executed: boolean;
  run?: RunRecord;
}

export const service = {
  GetState: () => call<AppState>("Service.GetState"),
  RunCommand: (prompt: string) => call<RunRecord>("Service.RunCommand", prompt),
  Stop: () => call<void>("Service.Stop"),
  RecordEscape: () => call<boolean>("Service.RecordEscape"),
  OnPhysicalInput: (reason: string) => call<void>("Service.OnPhysicalInput", reason),
  CancelClickPacing: () => call<boolean>("Service.CancelClickPacing"),
  ListMemoryFiles: () => call<MemoryFileMeta[]>("Service.ListMemoryFiles"),
  ReadMemoryFile: (path: string) => call<string>("Service.ReadMemoryFile", path),
  WriteMemoryFile: (path: string, content: string) =>
    call<void>("Service.WriteMemoryFile", path, content),
  TranscribeAndRun: (wavBase64: string, autoRun: boolean) =>
    call<VoiceResult>("Service.TranscribeAndRun", wavBase64, autoRun),
  ConfirmAction: (id: string, approved: boolean) =>
    call<boolean>("Service.ConfirmAction", id, approved),
  SetMode: (mode: string) => call<void>("Service.SetMode", mode),
  SaveConfig: (cfg: Config) => call<void>("Service.SaveConfig", cfg),
  SaveSecrets: (payload: {
    typesafeApiKey: string;
    openrouterApiKey: string;
    geminiApiKey: string;
    plannerApiKey: string;
  }) => call<void>("Service.SaveSecrets", payload),
  OpenPermissionPane: (pane: string) => call<void>("Service.OpenPermissionPane", pane),
  TestJEV: () => call<JEVPingResult>("Service.TestJEV"),
};

export const events = {
  onOverlay: (cb: (state: OverlayState) => void) => on<OverlayState>("notype:overlay", cb),
  onStep: (cb: (ev: StepEvent) => void) => on<StepEvent>("notype:step", cb),
  onConfirm: (cb: (req: ConfirmationRequest) => void) =>
    on<ConfirmationRequest>("notype:confirm", cb),
  onRunDone: (cb: (rec: RunRecord) => void) => on<RunRecord>("notype:run_done", cb),
};
