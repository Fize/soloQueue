package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	qqbot "github.com/xiaobaitu/soloqueue/internal/channel/qq"
	telegram "github.com/xiaobaitu/soloqueue/internal/channel/telegram"
	"github.com/xiaobaitu/soloqueue/internal/channel/wechat"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"gopkg.in/yaml.v3"
)

// ─── Agent (L1 orchestrator) ──────────────────────────────────────────────────

// AgentConfig holds per-agent-type settings. Currently only the L1 orchestrator.
type AgentConfig struct {
	// BuiltinMCPServers is the L1 orchestrator's built-in MCP server whitelist.
	// nil (unset) = load all built-in servers.
	// [] = explicit empty = load nothing.
	// ["builtin-lsp"] = whitelist, only load named servers.
	BuiltinMCPServers []string `json:"builtinMcpServers" yaml:"builtin_mcp_servers,omitempty"`

	// ExternalMCPServers is the L1 orchestrator's external MCP server whitelist.
	// nil (unset) = load all external servers.
	// [] = explicit empty = load nothing.
	// ["server1"] = whitelist, only load named servers.
	ExternalMCPServers []string `json:"externalMcpServers" yaml:"external_mcp_servers,omitempty"`
}

// ─── Speech ───────────────────────────────────────────────────────────────

// SpeechConfig controls local speech-to-text via whisper.cpp.
type SpeechConfig struct {
	Enabled  bool   `json:"enabled" yaml:"enabled,omitempty"`
	Model    string `json:"model"   yaml:"model,omitempty"`      // tiny / base / small / medium
	ModelDir string `json:"modelDir" yaml:"model_dir,omitempty"` // "" = ~/.soloqueue/models
}

// ClassifierConfig selects how the task classifier runs. Engine "laya" uses the local ONNX decision
// model instead of the configured LLM; the two are alternatives, never a chain.
type ClassifierConfig struct {
	Engine   string `json:"engine" yaml:"engine,omitempty"`      // llm | laya
	ModelDir string `json:"modelDir" yaml:"model_dir,omitempty"` // "" = work dir default
}

type Settings struct {
	Storage      StorageConfig       `json:"storage" yaml:"storage,omitempty"`
	Session      SessionConfig       `json:"session" yaml:"session,omitempty"`
	Log          LogConfig           `json:"log" yaml:"log,omitempty"`
	Tools        ToolsConfig         `json:"tools" yaml:"tools,omitempty"`
	Providers    []LLMProvider       `json:"providers" yaml:"providers,omitempty"`
	Models       []LLMModel          `json:"models" yaml:"models,omitempty"`
	Embedding    EmbeddingConfig     `json:"embedding" yaml:"embedding,omitempty"`
	ModelRoutes  ModelRoutesConfig   `json:"modelRoutes" yaml:"model_routes,omitempty"`
	Classifier   ClassifierConfig    `json:"classifier" yaml:"classifier,omitempty"`
	QQBots       []QQBotConfig       `json:"qqbots" yaml:"qqbots,omitempty"`
	WechatBots   []WechatBotConfig   `json:"wechatBots" yaml:"wechat_bots,omitempty"`
	WecomBots    []WecomBotConfig    `json:"wecomBots" yaml:"wecom_bots,omitempty"`
	TelegramBots []TelegramBotConfig `json:"telegramBots" yaml:"telegram_bots,omitempty"`
	Agent        AgentConfig         `json:"agent" yaml:"agent,omitempty"`
	LSPMCP       LSPMCPConfig        `json:"lspmcp" yaml:"lspmcp,omitempty"`
	Speech       SpeechConfig        `json:"speech" yaml:"speech,omitempty"`
	Errands      ErrandsConfig       `json:"errands" yaml:"errands,omitempty"`
	// Harnesses configures local coding agents by id: claude, codex, pi,
	// opencode, agy or codebuddy, where every field is optional, or one the
	// user adds with type "acp" and a command. A team leader selects one in its template.
	Harnesses map[string]HarnessConfig `json:"harnesses,omitempty" yaml:"harnesses,omitempty"`
}

// HarnessConfig locates one local coding agent.
type HarnessConfig struct {
	// Path is the executable. Empty looks it up on the service's PATH, which
	// may differ from the PATH of a terminal.
	Path string `json:"path,omitempty" yaml:"path,omitempty"`
	// Type "acp" adds a CLI that speaks the Agent Client Protocol, started with
	// Command: the program and its arguments.
	Type    string   `json:"type,omitempty" yaml:"type,omitempty"`
	Command []string `json:"command,omitempty" yaml:"command,omitempty"`
}

// HarnessProgram returns where harness id is found.
func (s Settings) HarnessProgram(id string) harness.Program {
	h := s.Harnesses[id]
	p := harness.Program{Path: h.Path}
	if h.Type == "acp" && len(h.Command) > 0 && h.Command[0] != "" {
		p.Command = h.Command
	}
	return p
}

// WecomBotConfig mirrors channel account settings; API responses omit Secret.
type WecomBotConfig struct {
	ID               string   `json:"id" yaml:"id,omitempty"`
	Name             string   `json:"name" yaml:"name,omitempty"`
	Enabled          bool     `json:"enabled" yaml:"enabled,omitempty"`
	BotID            string   `json:"botId" yaml:"bot_id,omitempty"`
	Secret           string   `json:"-" yaml:"secret,omitempty"`
	BindType         string   `json:"bind_type" yaml:"bind_type,omitempty"`
	BindAgent        string   `json:"bind_agent,omitempty" yaml:"bind_agent,omitempty"`
	WhitelistEnabled bool     `json:"whitelist_enabled" yaml:"whitelist_enabled,omitempty"`
	Whitelist        []string `json:"whitelist,omitempty" yaml:"whitelist,omitempty"`
}

// TelegramBotConfig stores the minimal user-facing Telegram account settings.
// BotToken is never serialized to JSON responses by the server handlers.
type TelegramBotConfig struct {
	ID               string   `json:"id" yaml:"id,omitempty"`
	Name             string   `json:"name" yaml:"name,omitempty"`
	Enabled          bool     `json:"enabled" yaml:"enabled,omitempty"`
	BotToken         string   `json:"-" yaml:"bot_token,omitempty"`
	BotID            int64    `json:"-" yaml:"bot_id,omitempty"`
	Username         string   `json:"username,omitempty" yaml:"username,omitempty"`
	BindType         string   `json:"bind_type" yaml:"bind_type,omitempty"`
	BindAgent        string   `json:"bind_agent,omitempty" yaml:"bind_agent,omitempty"`
	WhitelistEnabled bool     `json:"whitelist_enabled" yaml:"whitelist_enabled,omitempty"`
	Whitelist        []string `json:"whitelist,omitempty" yaml:"whitelist,omitempty"`
}

func (c TelegramBotConfig) ToTelegramConfig() telegram.Config {
	return telegram.Config{Enabled: c.Enabled, Token: c.BotToken, BotID: c.BotID}
}

// ─── WeChat Bot ─────────────────────────────────────────────────────────────

// WechatBotConfig configures an official WeChat iLink bot account.
type WechatBotConfig struct {
	ID               string   `json:"id" yaml:"id,omitempty"`
	Name             string   `json:"name" yaml:"name,omitempty"`
	Enabled          bool     `json:"enabled" yaml:"enabled,omitempty"`
	BotToken         string   `json:"-" yaml:"bot_token,omitempty"`
	BotID            string   `json:"-" yaml:"bot_id,omitempty"`
	BaseURL          string   `json:"baseUrl" yaml:"base_url,omitempty"`
	BotAgent         string   `json:"botAgent" yaml:"bot_agent,omitempty"`
	BindType         string   `json:"bind_type" yaml:"bind_type,omitempty"`
	BindAgent        string   `json:"bind_agent" yaml:"bind_agent,omitempty"`
	WhitelistEnabled bool     `json:"whitelist_enabled" yaml:"whitelist_enabled,omitempty"`
	Whitelist        []string `json:"whitelist" yaml:"whitelist,omitempty"`
}

func (c WechatBotConfig) ToWechatConfig(version string) wechat.Config {
	return wechat.Config{
		Enabled:  c.Enabled,
		Token:    c.BotToken,
		BotID:    c.BotID,
		BaseURL:  c.BaseURL,
		Version:  version,
		BotAgent: c.BotAgent,
	}
}

// ─── QQ Bot ──────────────────────────────────────────────────────────────────

// QQBotConfig is the configuration for QQ Bot WebSocket Gateway integration.
type QQBotConfig struct {
	ID               string   `json:"id"        yaml:"id,omitempty"`
	Name             string   `json:"name"      yaml:"name,omitempty"`
	Enabled          bool     `json:"enabled"   yaml:"enabled,omitempty"`
	AppID            string   `json:"appId"     yaml:"app_id,omitempty"`
	AppSecret        string   `json:"appSecret" yaml:"app_secret,omitempty"`
	Intents          int      `json:"intents,omitempty"   yaml:"intents,omitempty"`
	Sandbox          bool     `json:"sandbox,omitempty"   yaml:"sandbox,omitempty"`
	BindType         string   `json:"bind_type"  yaml:"bind_type,omitempty"`  // "l1" or "l2"
	BindAgent        string   `json:"bind_agent" yaml:"bind_agent,omitempty"` // Agent Template ID (for l2)
	WhitelistEnabled bool     `json:"whitelist_enabled" yaml:"whitelist_enabled,omitempty"`
	Whitelist        []string `json:"whitelist" yaml:"whitelist,omitempty"`
}

// ToQQBotConfig converts config.QQBotConfig to qqbot.Config.
func (c QQBotConfig) ToQQBotConfig() qqbot.Config {
	return qqbot.Config{
		Enabled:   c.Enabled,
		AppID:     c.AppID,
		AppSecret: c.AppSecret,
		Intents:   c.Intents,
		Sandbox:   c.Sandbox,
	}
}

// ─── Session ──────────────────────────────────────────────────────────────────

type SessionConfig struct {
	TimelineMaxFileMB int `json:"timelineMaxFileMB" yaml:"timeline_max_file_mb,omitempty"`
}

// ─── Log ──────────────────────────────────────────────────────────────────────

type LogConfig struct {
	Level   string `json:"level"   yaml:"level,omitempty"`
	Console bool   `json:"console" yaml:"console"`
	File    bool   `json:"file"    yaml:"file"`
}

// ─── Tools ────────────────────────────────────────────────────────────────────

// ToolsConfig is the runtime configuration for agent built-in tools
//
// File system limits / write limits / external tools (http / shell / web search) policies are all here.
// main.go will use these fields to construct internal/tools.Config and call tools.Build(cfg).
type ToolsConfig struct {
	// Read limits (0 = use compile-time built-in defaults)
	MaxFileSize  int64 `json:"maxFileSize"  yaml:"max_file_size,omitempty"`
	MaxMatches   int   `json:"maxMatches"   yaml:"max_matches,omitempty"`
	MaxLineLen   int   `json:"maxLineLen"   yaml:"max_line_len,omitempty"`
	MaxGlobItems int   `json:"maxGlobItems" yaml:"max_glob_items,omitempty"`

	// Write limits
	MaxWriteSize int64 `json:"maxWriteSize"       yaml:"max_write_size,omitempty"`

	// WebFetch
	HTTPAllowedHosts []string `json:"httpAllowedHosts,omitempty" yaml:"http_allowed_hosts,omitempty"`
	HTTPMaxBody      int64    `json:"httpMaxBody"      yaml:"http_max_body,omitempty"`
	HTTPTimeoutMs    int      `json:"httpTimeoutMs"    yaml:"http_timeout_ms,omitempty"`
	HTTPBlockPrivate bool     `json:"httpBlockPrivate" yaml:"http_block_private,omitempty"`

	// Bash
	ShellBlockRegexes []string `json:"shellBlockRegexes" yaml:"shell_block_regexes,omitempty"`
	ShellMaxOutput    int64    `json:"shellMaxOutput" yaml:"shell_max_output,omitempty"`

	// WebSearch
	WebSearchTimeoutMs int `json:"webSearchTimeoutMs" yaml:"web_search_timeout_ms,omitempty"`
	// TavilyAPIKey enables the Tavily search backend when set; empty falls back to DuckDuckGo.
	TavilyAPIKey string `json:"tavilyApiKey" yaml:"tavily_api_key,omitempty"`
	// TavilyAPIKeyEnv is an env var fallback for TavilyAPIKey (used when the direct key is empty).
	TavilyAPIKeyEnv string `json:"tavilyApiKeyEnv" yaml:"tavily_api_key_env,omitempty"`

	// ImageGen
	ImageModels []ImageModelConfig `json:"imageModels,omitempty" yaml:"image_models,omitempty"`
}

// ─── LLM Provider ─────────────────────────────────────────────────────────────

type RetryConfig struct {
	MaxRetries        int     `json:"maxRetries"        yaml:"max_retries,omitempty"`
	InitialDelayMs    int     `json:"initialDelayMs"    yaml:"initial_delay_ms,omitempty"`
	MaxDelayMs        int     `json:"maxDelayMs"        yaml:"max_delay_ms,omitempty"`
	BackoffMultiplier float64 `json:"backoffMultiplier" yaml:"backoff_multiplier,omitempty"`
}

// ResolveAPIKey returns the API key.
// If APIKey is set directly it takes priority; otherwise falls back to os.Getenv(APIKeyEnv).
func (p LLMProvider) ResolveAPIKey() string {
	if p.APIKey != "" {
		return p.APIKey
	}
	return os.Getenv(p.APIKeyEnv)
}

type LLMProvider struct {
	ID        string            `json:"id"        yaml:"id,omitempty"`
	Name      string            `json:"name"      yaml:"name,omitempty"`
	BaseURL   string            `json:"baseUrl"   yaml:"base_url,omitempty"`
	APIKey    string            `json:"apiKey"    yaml:"api_key,omitempty"`
	APIKeyEnv string            `json:"apiKeyEnv" yaml:"api_key_env,omitempty"`
	Enabled   bool              `json:"enabled"   yaml:"enabled,omitempty"`
	IsDefault bool              `json:"isDefault" yaml:"is_default,omitempty"`
	TimeoutMs int               `json:"timeoutMs" yaml:"timeout_ms,omitempty"`
	Retry     RetryConfig       `json:"retry"     yaml:"retry,omitempty"`
	Headers   map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// ─── LLM Model ────────────────────────────────────────────────────────────────

// GenerationParams model generation parameters (sampling control)
type GenerationParams struct {
	Temperature float64 `json:"temperature" yaml:"temperature,omitempty"`
	MaxTokens   int     `json:"maxTokens"   yaml:"max_tokens,omitempty"`
}

// ThinkingConfig thinking/reasoning configuration (DeepSeek V4 thinking mode)
type ThinkingConfig struct {
	// ReasoningEfforts declares which reasoning efforts this model supports. An
	// empty set means the model never thinks; "off" means the provider accepts
	// disabling thinking, which is not universal.
	// The order is significant: the UI renders the choices in this order.
	ReasoningEfforts []string `json:"reasoningEfforts" yaml:"reasoning_efforts,omitempty"`
	// ReasoningEffort is the legacy single-value field. It is only read when
	// loading an old configuration and is always cleared when saving.
	ReasoningEffort string `json:"-" yaml:"reasoning_effort,omitempty"`
	// ThinkingType is the value for the thinking.type field sent to the LLM API.
	// Default "enabled" (DeepSeek convention). Use "adaptive" for MiniMax M3 and other
	// OpenAI-compatible providers that expect "adaptive" instead of "enabled".
	ThinkingType string `json:"thinkingType" yaml:"thinking_type,omitempty"`
}

type LLMModel struct {
	ID            string           `json:"id"            yaml:"id,omitempty"`
	ProviderID    string           `json:"providerId"    yaml:"provider_id,omitempty"`
	Name          string           `json:"name"          yaml:"name,omitempty"`
	APIModel      string           `json:"apiModel,omitempty"      yaml:"api_model,omitempty"`
	ContextWindow int              `json:"contextWindow" yaml:"context_window,omitempty"`
	Enabled       bool             `json:"enabled"       yaml:"enabled,omitempty"`
	Generation    GenerationParams `json:"generation"    yaml:"generation,omitempty"`
	Thinking      ThinkingConfig   `json:"thinking"      yaml:"thinking,omitempty"`
	Vision        bool             `json:"vision"        yaml:"vision,omitempty"` // supports multimodal image_url content
}

// ─── Embedding ────────────────────────────────────────────────────────────────

type EmbeddingProvider struct {
	ID        string `json:"id"        yaml:"id,omitempty"`
	Name      string `json:"name"      yaml:"name,omitempty"`
	BaseURL   string `json:"baseUrl"   yaml:"base_url,omitempty"`
	APIKey    string `json:"apiKey"    yaml:"api_key,omitempty"`
	APIKeyEnv string `json:"apiKeyEnv" yaml:"api_key_env,omitempty"`
	Enabled   bool   `json:"enabled"   yaml:"enabled,omitempty"`
}

type EmbeddingModel struct {
	ID         string `json:"id"         yaml:"id,omitempty"`
	ProviderID string `json:"providerId" yaml:"provider_id,omitempty"`
	Name       string `json:"name"       yaml:"name,omitempty"`
	Dimension  int    `json:"dimension"  yaml:"dimension,omitempty"`
	BatchSize  int    `json:"batchSize"  yaml:"batch_size,omitempty"`
	Normalize  bool   `json:"normalize"  yaml:"normalize,omitempty"`
	Enabled    bool   `json:"enabled"    yaml:"enabled,omitempty"`
	IsDefault  bool   `json:"isDefault"  yaml:"is_default,omitempty"`
}

type LocalEmbeddingConfig struct {
	Model  string `json:"model" yaml:"model,omitempty"`
	Device string `json:"device" yaml:"device,omitempty"`
}

// EmbeddingConfig selects durable long-term memory: disabled, BM25+KG only,
// or BM25+KG plus local/remote vectors. Enabled gates the entire memory engine.
type EmbeddingConfig struct {
	Local         LocalEmbeddingConfig `json:"local" yaml:"local,omitempty"`
	Enabled       bool                 `json:"enabled"       yaml:"enabled,omitempty"`
	MinSimilarity float32              `json:"minSimilarity" yaml:"min_similarity,omitempty"`
	Provider      string               `json:"provider"      yaml:"provider,omitempty"`   // "none", "openai", "onnx"
	ModelName     string               `json:"modelName"     yaml:"model_name,omitempty"` // model name for API
	Providers     []EmbeddingProvider  `json:"providers"     yaml:"providers,omitempty"`
	Models        []EmbeddingModel     `json:"models"        yaml:"models,omitempty"`
}

// ─── Model Routes ─────────────────────────────────────────────────────────────

// ModelRoutesConfig names the models in use. Task routing classifies work but
// never resolves a model.
//
// Default serves every conversation turn. Background serves short work the user
// is not waiting on (persona reflection, conversation summaries, the profile
// helper) and may be a smaller model; empty means "use the default model".
//
// Each route can also carry a reasoning effort. For the default route an empty
// effort means "not chosen" (the provider decides) and "off" disables thinking.
// For the background route an empty effort means thinking stays off, which is
// what background calls always did before this setting existed. A non-empty
// effort must be one the route's model declares.
type ModelRoutesConfig struct {
	Default          string `json:"default" yaml:"default,omitempty"`
	DefaultEffort    string `json:"defaultEffort" yaml:"default_effort,omitempty"`
	Background       string `json:"background" yaml:"background,omitempty"`
	BackgroundEffort string `json:"backgroundEffort" yaml:"background_effort,omitempty"`
	// Fallback is the pre-rename key: read for compatibility, cleared on save.
	Fallback string `json:"-" yaml:"fallback,omitempty"`
}

// Ref returns the configured model reference, preferring the current key.
func (c ModelRoutesConfig) Ref() string {
	if c.Default != "" {
		return c.Default
	}
	return c.Fallback
}

// parseProviderModelID parses config value in "provider:id" format
func parseProviderModelID(s string) (providerID, modelID string, ok bool) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// ─── Image Model ─────────────────────────────────────────────────────────────

// ImageModelConfig configures the image generation model.
type ImageModelConfig struct {
	ID           string `json:"id"           yaml:"id,omitempty"`
	Name         string `json:"name"         yaml:"name,omitempty"`
	Provider     string `json:"provider"     yaml:"provider,omitempty"`
	SecretId     string `json:"secretId"     yaml:"secret_id,omitempty"`
	SecretIdEnv  string `json:"secretIdEnv"  yaml:"secret_id_env,omitempty"`
	SecretKey    string `json:"secretKey"    yaml:"secret_key,omitempty"`
	SecretKeyEnv string `json:"secretKeyEnv" yaml:"secret_key_env,omitempty"`
	APIKey       string `json:"apiKey"       yaml:"api_key,omitempty"`
	APIKeyEnv    string `json:"apiKeyEnv"    yaml:"api_key_env,omitempty"`
	APIBaseHost  string `json:"apiBaseHost"  yaml:"api_base_host,omitempty"`
	Region       string `json:"region"       yaml:"region,omitempty"`
	IsDefault    bool   `json:"isDefault"    yaml:"is_default,omitempty"`
	Enabled      bool   `json:"enabled"      yaml:"enabled,omitempty"`
}

// ─── LSP MCP (built-in LSP-based MCP server) ───────────────────────────────

// LSPMCPConfig configures the built-in LSP-based MCP server.
type LSPMCPConfig struct {
	Servers []LSPMCPEntry `json:"servers,omitempty" yaml:"servers"`
}

// LSPMCPEntry is a single LSP server entry in settings.yaml.
// When the servers list is empty, all built-in servers are used.
type LSPMCPEntry struct {
	ID         string   `json:"id" yaml:"id"`
	Command    string   `json:"command" yaml:"command"`
	Args       []string `json:"args" yaml:"args"`
	Languages  []string `json:"languages" yaml:"languages"`
	Extensions []string `json:"extensions" yaml:"extensions"`
	Disabled   bool     `json:"disabled" yaml:"disabled"`
}

// MarshalYAML customizes AgentConfig YAML output so nil slices are omitted
// while empty slices are preserved as []. This preserves the semantic difference
// between "load all" (nil) and "load none" ([]).
func (a AgentConfig) MarshalYAML() (interface{}, error) {
	if a.BuiltinMCPServers == nil && a.ExternalMCPServers == nil {
		return map[string]interface{}{}, nil
	}
	type raw struct {
		BuiltinMCPServers  []string `yaml:"builtin_mcp_servers"`
		ExternalMCPServers []string `yaml:"external_mcp_servers"`
	}
	return raw{
		BuiltinMCPServers:  a.BuiltinMCPServers,
		ExternalMCPServers: a.ExternalMCPServers,
	}, nil
}

// MarshalYAMLWithComments serializes Settings into a YAML byte slice with section comments.
func (s Settings) MarshalYAMLWithComments() ([]byte, error) {
	var root yaml.Node
	root.Kind = yaml.DocumentNode

	mapping := &yaml.Node{Kind: yaml.MappingNode}
	root.Content = append(root.Content, mapping)

	sections := []struct {
		name    string
		comment string
		value   interface{}
	}{
		{"session", "Session settings", s.Session},
		{"log", "Logging settings", s.Log},
		{"providers", "LLM providers", s.Providers},
		{"models", "LLM models", s.Models},
		{"model_routes", "Default LLM model", s.ModelRoutes},
		{"classifier", "Task classifier engine", s.Classifier},
		{"embedding", "Embedding settings", s.Embedding},
		{"qqbots", "QQ bot integrations", s.QQBots},
		{"wechat_bots", "WeChat iLink bot integrations", s.WechatBots},
		{"telegram_bots", "Telegram bot integrations", s.TelegramBots},
		{"wecom_bots", "WeCom AI bot integrations", s.WecomBots},
		{"lspmcp", "Built-in LSP-based MCP servers", s.LSPMCP},
		{"tools", "Tool execution limits", s.Tools},
		{"speech", "Local speech-to-text via whisper.cpp", s.Speech},
		{"errands", "Autonomous errand work: working hours and concurrency", s.Errands},
		{"agent", "MCP server whitelists: nil/omitted = load all; [] = load none", s.Agent},
	}

	for i, sec := range sections {
		key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: sec.name}
		if sec.comment != "" {
			comment := sec.comment
			if i > 0 {
				comment = "\n" + comment
			}
			key.HeadComment = comment
		}
		value, err := valueToYAMLNode(sec.value)
		if err != nil {
			return nil, fmt.Errorf("marshal section %q: %w", sec.name, err)
		}
		mapping.Content = append(mapping.Content, key, value)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder: %w", err)
	}

	var out strings.Builder
	out.WriteString("# SoloQueue Configuration File\n")
	out.WriteString("# This file is the single source of truth for SoloQueue configuration.\n")
	out.WriteString("# Direct edits are picked up automatically while the server is running.\n\n")
	out.Write(buf.Bytes())
	return []byte(out.String()), nil
}

// valueToYAMLNode converts a value into a yaml.Node by round-tripping through the
// standard YAML encoder. This lets us assemble a single document where each section
// carries a leading comment without wrapping sections in extra indentation levels.
func valueToYAMLNode(v interface{}) (*yaml.Node, error) {
	data, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}, nil
	}
	return doc.Content[0], nil
}
