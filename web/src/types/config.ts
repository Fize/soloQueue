// ─── Config Types ────────────────────────────────────────────────────────────

export interface SessionConfig {
  timelineMaxFileMB: number;
}

export interface LogConfig {
  level: string;
  console: boolean;
  file: boolean;
}

export interface RetryConfig {
  maxRetries: number;
  initialDelayMs: number;
  maxDelayMs: number;
  backoffMultiplier: number;
}

export interface LLMProvider {
  id: string;
  name: string;
  baseUrl: string;
  apiKey?: string;
  apiKeyEnv: string;
  enabled: boolean;
  isDefault: boolean;
  timeoutMs: number;
  retry: RetryConfig;
  headers?: Record<string, string>;
}

export interface GenerationParams {
  temperature: number;
  maxTokens: number;
}

export interface ThinkingConfig {
  /**
   * Ordered capabilities the model declares (`off|low|medium|high|xhigh|max`).
   * The session picks at most one; the UI renders them in this order. An empty
   * set means the model never thinks; `off` means it accepts being silenced.
   */
  reasoningEfforts?: string[];
  /** @deprecated Legacy single value, read only for migration; never sent back. */
  readonly reasoningEffort?: string;
  thinkingType?: string;
}

export interface LLMModel {
  id: string;
  providerId: string;
  name: string;
  apiModel?: string;
  contextWindow: number;
  enabled: boolean;
  generation: GenerationParams;
  thinking: ThinkingConfig;
  vision?: boolean;
}

export interface ProviderDeleteResult {
  deleted: string;
  deletedModels: string[];
  deletedModelCount: number;
}

export interface ImageModelConfig {
  id: string;
  name: string;
  provider: string;
  secretId: string;
  secretIdEnv: string;
  secretKey: string;
  secretKeyEnv: string;
  apiKey: string;
  apiKeyEnv: string;
  apiBaseHost: string;
  region: string;
  isDefault: boolean;
  enabled: boolean;
}

export interface ToolsConfig {
  maxFileSize: number;
  maxMatches: number;
  maxLineLen: number;
  maxGlobItems: number;
  maxWriteSize: number;
  httpAllowedHosts?: string[];
  httpMaxBody: number;
  httpTimeoutMs: number;
  httpBlockPrivate: boolean;
  shellBlockRegexes?: string[];
  shellMaxOutput: number;
  webSearchTimeoutMs: number;
  tavilyApiKey?: string;
  tavilyApiKeyEnv?: string;
  imageModels?: ImageModelConfig[];
}

export interface EmbeddingProvider {
  id: string;
  name: string;
  baseUrl: string;
  apiKey?: string;
  apiKeyEnv: string;
  enabled: boolean;
}

export interface EmbeddingModel {
  id: string;
  providerId: string;
  name: string;
  dimension: number;
  batchSize: number;
  normalize: boolean;
  enabled: boolean;
  isDefault: boolean;
}

export interface EmbeddingStatus {
  provider: 'none' | 'openai' | 'onnx';
  state: 'disabled' | 'preparing' | 'downloading' | 'loading' | 'reindexing' | 'ready' | 'error' | 'cancelled';
  model: string;
  device: 'auto' | 'cpu';
  backend: string;
  dimension: number;
  downloadedBytes: number;
  totalBytes: number;
  indexed: number;
  pending: number;
  failed: number;
  error?: string;
  fallbackReason?: string;
}

export type EmbeddingAction = 'retry' | 'cancel' | 'reindex';

export interface EmbeddingConfig {
  enabled: boolean;
  minSimilarity: number;
  provider: string;
  modelName: string;
  local?: { model: string; device: 'auto' | 'cpu' };
  providers: EmbeddingProvider[];
  models: EmbeddingModel[];
}

export interface ClassifierConfig {
  engine: 'llm' | 'laya';
  modelDir?: string;
}

export interface ClassifierStatus {
  state: 'disabled' | 'preparing' | 'downloading' | 'loading' | 'ready' | 'error';
  model: string;
  device: string;
  backend: string;
  downloadedBytes: number;
  totalBytes: number;
  error?: string;
}

export type ClassifierAction = 'retry' | 'cancel';

export interface ModelRoutesConfig {
	/** Model for conversations, as "provider:model"; empty means the first enabled model. */
	default: string;
	/** Reasoning effort for the default model: "" = provider decides, "off" = no thinking. */
	defaultEffort?: string;
	/** Model for work nobody waits on (reflection, summaries, the profile helper); empty = the default model. */
	background?: string;
	/** Reasoning effort for background work; "" = thinking off. */
	backgroundEffort?: string;
}

export interface QQBotConfig {
  id?: string;
  name?: string;
  enabled: boolean;
  appId: string;
  appSecret: string;
  intents: number;
  sandbox: boolean;
  bind_type?: string;
  bind_agent?: string;
  whitelist_enabled?: boolean;
  whitelist?: string[];
}

export interface WeChatAccountView {
  id: string;
  name: string;
  enabled: boolean;
  connected: boolean;
  credentialConfigured: boolean;
  botIdMasked?: string;
  baseUrl?: string;
  botAgent?: string;
  bind_type: "l1" | "l2";
  bind_agent?: string;
  whitelist_enabled: boolean;
  whitelist: string[];
}

export interface WecomBotConfig {
  id: string
  name: string
  enabled: boolean
  botId: string
  credentialConfigured: boolean
  connected: boolean
  state: string
  error?: string
  bind_type: 'l1' | 'l2'
  bind_agent?: string
  whitelist_enabled?: boolean
  whitelist?: string[]
}

export interface TelegramBotConfig {
  id: string
  name: string
  enabled: boolean
  credentialConfigured: boolean
  connected: boolean
  botIdMasked?: string
  username?: string
  bind_type: 'l1' | 'l2'
  bind_agent?: string
  whitelist_enabled?: boolean
  whitelist?: string[]
}

export type WeChatLoginStatus =
  | "creating_qr"
  | "awaiting_scan"
  | "scanned"
  | "awaiting_confirmation"
  | "awaiting_verification"
  | "connected"
  | "already_connected"
  | "expired"
  | "cancelled"
  | "failed";

export interface WeChatLoginSnapshot {
  sessionId: string;
  accountId: string;
  status: WeChatLoginStatus;
  qrPayload?: string;
  expiresAt: string;
  message?: string;
}

export interface StartWeChatLoginRequest {
  accountId: string;
  name: string;
  bindType: "l1" | "l2";
  bindAgent?: string;
}

export interface L1AgentSettings {
  builtinMcpServers?: string[];
  externalMcpServers?: string[];
}

export interface SpeechConfig {
  enabled: boolean;
  model: string;     // tiny | base | small | medium
  modelDir: string;  // "" = ~/.soloqueue/models
}

export interface SpeechStatus {
  enabled: boolean;
  model: string;
  modelDir: string;
  modelPath: string;
  modelExists: boolean;
  whisperBinary: string;
  whisperAvailable: boolean;
  silkDecoder: string;
  silkAvailable: boolean;
  ffmpegBinary: string;
  ffmpegAvailable: boolean;
  ready: boolean;
}

export interface SpeechInstallResponse {
  success: boolean;
  binaryPath?: string;
  modelPath?: string;
  silkPath?: string;
  ffmpegPath?: string;
  binaryMessage?: string;
  modelMessage?: string;
  silkMessage?: string;
  ffmpegMessage?: string;
  error?: string;
  detail?: string;  // step-by-step instructions on failure
}

export interface AppConfig {
  session: SessionConfig;
  log: LogConfig;
  tools: ToolsConfig;
  providers: LLMProvider[];
  models: LLMModel[];
  embedding: EmbeddingConfig;
	modelRoutes: ModelRoutesConfig;
  qqbots: QQBotConfig[];
  wechatBots?: WeChatAccountView[];
  telegramBots?: TelegramBotConfig[];
  wecomBots?: WecomBotConfig[];
  agent: L1AgentSettings;
  lspmcp: LSPMCPConfig;
  speech: SpeechConfig;
}

// ─── Cron/Timer Task Types ──────────────────────────────────────────────────

export interface CronTask {
  id: string;
  title: string;
  /** Empty provider_id/model_id: the task follows the default model. */
  provider_id: string;
  model_id: string;
  /** Empty: the model's route decides; "off" disables thinking. */
  reasoning_effort: string;
  expression: string;
  instruction: string;
  target_agent: string;
  status: "active" | "paused" | "running" | "completed" | "failed";
  /** Send each run's result to the notification channel (WeChat, QQ). */
  notify: boolean;
  last_run_at?: string;
  next_run_at: string;
  created_at: string;
  updated_at: string;
}

export interface CreateCronTaskRequest {
  title: string;
  provider_id?: string;
  model_id?: string;
  reasoning_effort?: string;
  expression: string;
  instruction: string;
  target_agent?: string;
  /** Omitted: one-time tasks notify, recurring tasks do not. */
  notify?: boolean;
}

export interface UpdateCronTaskRequest {
  title?: string;
  /** Present model_id replaces the selection; "" follows the default model. */
  provider_id?: string;
  model_id?: string;
  reasoning_effort?: string;
  expression?: string;
  instruction?: string;
  target_agent?: string;
  status?: "active" | "paused";
  /** Omitted: the current setting is kept. */
  notify?: boolean;
}

// ─── Cron Execution History Types ───────────────────────────────────────────

export interface CronExecutionRecord {
  details_expired?: boolean;
  terminal_code?: string;
  id: string;
  task_id: string;
  executed_at: string;
  completed_at: string;
  duration_ms: number;
  status: "success" | "failed" | "panic";
  result_summary: string;
  error_message: string;
  target_agent: string;
  model_id: string;
  provider_id: string;
  reasoning_effort?: string;
  timeline_dir: string;
}

export interface CronHistoryDetail {
  execution: CronExecutionRecord;
  events: TimelineEvent[];
}

export interface TimelineEvent {
  ts: string;
  type: "message" | "control";
  msg?: TimelineMessage;
  ctrl?: TimelineControl;
}

export interface TimelineMessage {
  role: string;
  content: string;
  reasoning?: string;
  name?: string;
  tool_call_id?: string;
  tool_calls?: TimelineToolCall[];
  ephemeral?: boolean;
  agent_id?: string;
  ts?: string;
}

export interface TimelineToolCall {
  id: string;
  type: string;
  name: string;
  arguments: string;
}

export interface TimelineControl {
  action: string;
  reason?: string;
  content?: string;
}

// ─── LSP MCP ──────────────────────────────────────────────────────────────────

export interface LSPMCPEntry {
  id: string;
  command: string;
  args: string[];
  languages: string[];
  extensions: string[];
  disabled: boolean;
}

export interface LSPMCPConfig {
  servers: LSPMCPEntry[];
}
