// Package server exposes SoloQueue's REST + WebSocket API using chi router.
//
// Routes:
//
//	GET /healthz → {"status":"ok"}
//	GET /ws → WebSocket for real-time runtime/agent state updates
//	GET /api/plans → list plans
//	GET /api/plans/{id} → get plan detail
//	PUT /api/plans/{id} → update plan
//	DELETE /api/plans/{id} → delete plan
//	PATCH /api/plans/{id}/status → change plan status
//	GET /api/plans/{id}/todos → list todo items
//	PUT /api/plans/{id}/todos/{todoId} → update todo item
//	DELETE /api/plans/{id}/todos/{todoId} → delete todo item
//	PATCH /api/plans/{id}/todos/{todoId}/toggle → toggle completion
//	POST /api/plans/{id}/todos/reorder → reorder todo items
//	GET /api/todos/{id}/dependencies → get dependency graph
//	PUT /api/todos/{id}/dependencies → set dependencies
//	GET /api/agents/{id}/profile → get agent soul & rules
//	PUT /api/agents/{id}/profile → update agent soul & rules
//	GET /api/agents/{id}/config → get agent template YAML + system prompt
//	GET /api/teams → list teams
//	GET /api/skills → list installed skills (read-only)
//	GET /api/files/content?path=<path> → serve file from plan dir or team workspace
//	GET /api/files/list?dir=<path> → list directory contents
//	GET /api/files/info?path=<path> → get file metadata
package server

import (
	"context"
	"encoding/json"
	"github.com/xiaobaitu/soloqueue/internal/storage"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	_ "net/http/pprof"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/assets"
	"github.com/xiaobaitu/soloqueue/internal/channel/wechat"
	"github.com/xiaobaitu/soloqueue/internal/channel/wecom"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/llm/chatgpt"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/preview"
	"github.com/xiaobaitu/soloqueue/internal/router/laya"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

// Mux is the root HTTP handler.
type Mux struct {
	// transcripts carries the live transcript of every session this Mux
	// serves; the session owners publish into it.
	transcripts       *transcript.Registry
	storage           *storage.Manager
	storageMu         sync.Mutex
	embedding         *engine.VectorManager
	classifier        *laya.Manager
	log               *logger.Logger
	mux               chi.Router
	workDir           string
	registry          *agent.Registry
	supervisorsFn     func() []*agent.Supervisor
	configSvc         *config.GlobalService
	wechatLogin       *wechat.LoginManager
	wecomStatus       func(string) wecom.Status
	runtimeMetrics    *RuntimeMetrics
	accessLogger      *httpAccessLogger
	templates         []agent.AgentTemplate
	groupsDir         string // if set, groups are reloaded from disk on each request
	hub               *Hub
	toolsCfg          *tools.Config
	skillReg          *skill.SkillRegistry
	skillDirs         map[string]string // installed skill scope → path
	rebuildPrompt     func() error      // rebuilds L1 system prompt after soul/rules edit
	reloadTeamCatalog func() error
	agentsDir         string       // path to ~/.soloqueue/agents directory
	mcpLoader         *mcp.Loader  // MCP config loader for /api/mcp endpoints
	mcpManager        *mcp.Manager // MCP server manager for /api/mcp/available endpoint
	sessionMgr        *session.SessionManager
	l2Store           *session.L2SessionStore     // L2 multi-session store (nil if not configured)
	teamstore         *store.Store                // team/agent DB store; nil if not backed by SQLite
	onConfigChange    func(config.Settings) error // callback on LLM config update
	sharedDB          *db.DB                      // for metric reporting
	webFS             fs.FS
	statusFS          fs.FS
	frontendMode      FrontendMode
	chatGPTAccount    *chatgpt.Manager
	profileLLM        ProfileLLM        // fast model for user-profile drafting; nil when unavailable
	profileEvidence   ProfileEvidence   // long-term memory source for profile updates; may be nil
	personaRefresh    PersonaRefresh    // runs the persona reflection on demand; nil when unavailable
	errands           *errand.Store     // errand list; nil when not configured
	errandDir         *errand.Directory // project/team resolution for errands
	errandWorktrees   *errand.Worktrees // merge / push / cleanup; shared with the Runner for repository locks
	previews          *preview.Manager  // p-<id> hostnames → local ports; nil disables previews
	harnesses         harnessChecks
}

// FrontendMode controls which browser bundle is exposed by the API mux.
type FrontendMode string

const (
	FrontendStatus FrontendMode = "status"
	FrontendWeb    FrontendMode = "web"
	FrontendStart  FrontendMode = "start"
	FrontendNone   FrontendMode = "none"
)

// MuxOption is a functional option for NewMux.
type MuxOption func(*Mux)

// WithRegistry sets the agent registry for the /api/agents and /api/runtime endpoints.
func WithRegistry(reg *agent.Registry) MuxOption {
	return func(m *Mux) { m.registry = reg }
}

// WithSupervisors sets the function to retrieve supervisors for /api/agents.
func WithSupervisors(fn func() []*agent.Supervisor) MuxOption {
	return func(m *Mux) { m.supervisorsFn = fn }
}

// WithConfigService sets the config service for /api/config endpoints.
func WithConfigService(svc *config.GlobalService) MuxOption {
	return func(m *Mux) { m.configSvc = svc }
}

// WithWecomStatus reports authentication state rather than credential presence.
func WithWecomStatus(status func(string) wecom.Status) MuxOption {
	return func(m *Mux) { m.wecomStatus = status }
}

// WithWechatLoginManager enables the desktop WeChat QR login endpoints.
func WithWechatLoginManager(manager *wechat.LoginManager) MuxOption {
	return func(m *Mux) { m.wechatLogin = manager }
}

// WithRuntimeMetrics sets the runtime metrics source for /api/runtime.
func WithRuntimeMetrics(rm *RuntimeMetrics) MuxOption {
	return func(m *Mux) { m.runtimeMetrics = rm }
}

// WithTemplates sets the agent templates for /api/teams.
// Groups are loaded separately via WithGroupsDir for hot-reload support.
func WithTemplates(templates []agent.AgentTemplate) MuxOption {
	return func(m *Mux) {
		m.templates = templates
	}
}

// WithGroupsDir sets the groups directory for hot-reload support.
// When set, groups are reloaded from disk on each request (allowedRoots).
func WithGroupsDir(dir string) MuxOption {
	return func(m *Mux) { m.groupsDir = dir }
}

// WithHub sets the WebSocket Hub for the /ws endpoint and state broadcasting.
func WithHub(hub *Hub) MuxOption {
	return func(m *Mux) { m.hub = hub }
}

// WithToolsConfig sets the tools configuration for the /api/tools endpoint.
func WithToolsConfig(cfg *tools.Config) MuxOption {
	return func(m *Mux) { m.toolsCfg = cfg }
}

// WithSkillRegistry sets the skill registry for the /api/skills endpoint.
func WithSkillRegistry(reg *skill.SkillRegistry) MuxOption {
	return func(m *Mux) { m.skillReg = reg }
}

// WithSkillDirs sets the installed skill directories used by the registry.
func WithSkillDirs(dirs map[string]string) MuxOption {
	return func(m *Mux) { m.skillDirs = dirs }
}

// WithAgentsDir sets the agents directory for /api/agents/{id}/config.
func WithAgentsDir(dir string) MuxOption {
	return func(m *Mux) { m.agentsDir = dir }
}

// WithPromptRebuild sets the callback that rebuilds the L1 system prompt.
// Called after soul/rules are updated via the API.
func WithPromptRebuild(fn func() error) MuxOption {
	return func(m *Mux) { m.rebuildPrompt = fn }
}

func WithTeamCatalogReload(fn func() error) MuxOption {
	return func(m *Mux) { m.reloadTeamCatalog = fn }
}

// WithMCPLoader sets the MCP config loader for /api/mcp endpoints.
func WithMCPLoader(loader *mcp.Loader) MuxOption {
	return func(m *Mux) { m.mcpLoader = loader }
}

// WithMCPManager sets the MCP server manager for /api/mcp/available endpoint.
func WithMCPManager(mgr *mcp.Manager) MuxOption {
	return func(m *Mux) { m.mcpManager = mgr }
}

// WithTeamStore sets the team/agent SQLite store for CRUD endpoints.
// When nil, POST/PUT/DELETE team and agent endpoints return 503;
// GET endpoints fall back to file-based loading.
func WithTeamStore(store *store.Store) MuxOption {
	return func(m *Mux) { m.teamstore = store }
}

// WithOnConfigChange sets the callback triggered when database configurations change.
func WithOnConfigChange(fn func(config.Settings) error) MuxOption {
	return func(m *Mux) { m.onConfigChange = fn }
}

// WithSessionManager sets the session manager for /api/session endpoints.
func WithSessionManager(mgr *session.SessionManager) MuxOption {
	return func(m *Mux) { m.sessionMgr = mgr }
}

// WithTranscriptRegistry shares the registry the session owners publish
// into. Without it the Mux creates its own and installs it in the session
// manager and L2 store it was given.
func WithTranscriptRegistry(reg *transcript.Registry) MuxOption {
	return func(m *Mux) { m.transcripts = reg }
}

// WithL2SessionStore sets the L2 session store for /api/session/l2 endpoints.
func WithL2SessionStore(store *session.L2SessionStore) MuxOption {
	return func(m *Mux) { m.l2Store = store }
}

// WithClassifierManager exposes the local task classifier's lifecycle status and actions.
func WithClassifierManager(manager *laya.Manager) MuxOption {
	return func(m *Mux) { m.classifier = manager }
}

// WithEmbeddingManager exposes local lifecycle status and actions.
func WithEmbeddingManager(manager *engine.VectorManager) MuxOption {
	return func(m *Mux) { m.embedding = manager }
}

// WithSharedDB sets the SQLite DB for token and router stats.
func WithSharedDB(db *db.DB) MuxOption {
	return func(m *Mux) { m.sharedDB = db }
}

// WithErrands enables the errand API.
func WithErrands(st *errand.Store, dir *errand.Directory) MuxOption {
	return func(m *Mux) {
		m.errands = st
		m.errandDir = dir
	}
}

// WithErrandWorktrees enables merging, pushing and cleaning up errand
// branches. Pass the Runner's instance so git operations share its locks.
func WithErrandWorktrees(w *errand.Worktrees) MuxOption {
	return func(m *Mux) { m.errandWorktrees = w }
}

// WithPreviews serves p-<id> hostnames from the preview manager and enables
// /api/previews.
func WithPreviews(p *preview.Manager) MuxOption {
	return func(m *Mux) { m.previews = p }
}

// WithWebFS overrides the embedded Web Console filesystem.
func WithWebFS(fsys fs.FS) MuxOption { return func(m *Mux) { m.webFS = fsys } }

// WithStatusFS overrides the embedded Status UI filesystem.
func WithStatusFS(fsys fs.FS) MuxOption { return func(m *Mux) { m.statusFS = fsys } }

// WithFrontendMode selects the static bundle mounted by the API mux.
func WithFrontendMode(mode FrontendMode) MuxOption { return func(m *Mux) { m.frontendMode = mode } }

// SetHub sets the WebSocket Hub after construction. This is useful when the
// Hub needs a reference to the Mux (circular dependency).
func (m *Mux) SetHub(hub *Hub) {
	m.hub = hub
}

// NewMux creates a new HTTP handler with registered routes.
// workDir is the soloqueue data directory (usually ~/.soloqueue).
// Optional dependencies (registry, configSvc, runtimeMetrics) are passed via MuxOption;
// if nil, their respective endpoints return 503.
func NewMux(workDir string, log *logger.Logger, opts ...MuxOption) *Mux {
	r := chi.NewRouter()

	m := &Mux{
		log:     log,
		mux:     r,
		workDir: workDir,
	}

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(m.corsMiddleware)
	r.Use(sameOriginWriteGuard)

	r.Use(middleware.Recoverer)

	for _, opt := range opts {
		opt(m)
	}

	if m.transcripts == nil {
		m.transcripts = transcript.NewRegistry(transcript.DefaultConfig())
	}
	if m.sessionMgr != nil {
		m.sessionMgr.SetTranscriptRegistry(m.transcripts)
	}
	if m.l2Store != nil {
		m.l2Store.SetTranscriptRegistry(m.transcripts)
	}

	if m.webFS == nil {
		m.webFS = assets.WebFS()
	}
	if m.statusFS == nil {
		m.statusFS = assets.StatusFS()
	}
	if m.frontendMode == "" {
		m.frontendMode = FrontendStatus
	}

	if m.teamstore == nil && m.workDir != "" {
		m.teamstore = store.NewStore(
			filepath.Join(m.workDir, "groups"),
			filepath.Join(m.workDir, "agents"),
			m.sharedDB,
		)
	}
	if m.workDir != "" {
		m.chatGPTAccount, _ = chatgpt.ForWorkDir(m.workDir)
	}

	// Wire config service hot-reload and on-change callback.
	if m.configSvc != nil {
		if m.onConfigChange != nil {
			m.configSvc.SetOnChange(m.onConfigChange)
		}
		if err := m.configSvc.Watch(); err != nil && log != nil {
			log.WarnContext(context.Background(), logger.CatConfig, "failed to watch config file", "err", err.Error())
		}
	}

	if m.configSvc != nil {
		var database *db.DB
		if m.sharedDB != nil {
			database = m.sharedDB
		}
		m.storage = storage.New(workDir, func() config.StorageConfig { return m.configSvc.Get().EffectiveStorage() }, database)
		m.storage.Start(context.Background())
	}

	// HTTP access logger — writes to logs/http/ with 15-day retention, 50MiB max per file
	accessLogDir := filepath.Join(workDir, "logs", "http")
	al, err := newHTTPAccessLogger(accessLogDir, 50, 15)
	if err != nil && log != nil {
		log.ErrorContext(context.Background(), logger.CatHTTP, "failed to create access logger", "err", err.Error())
	}
	if al != nil {
		m.accessLogger = al
		r.Use(al.Middleware)
	}

	r.Get("/api/storage", m.handleStorage)
	r.Put("/api/storage", m.handleStorageUpdate)
	r.Post("/api/storage/preview", m.handleStoragePreview)
	r.Post("/api/storage/cleanup", m.handleStorageCleanup)
	m.registerObservabilityRoutes(r)

	// WebSocket
	r.Get("/ws", m.handleWebSocket)

	// pprof debugging
	r.Get("/debug/*", func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/debug/" + chi.URLParam(r, "*")
		http.DefaultServeMux.ServeHTTP(w, r)
	})

	// Session routes
	r.Route("/api/session", func(r chi.Router) {
		r.Get("/", m.handleGetSessionStatus)
		r.Post("/ask", m.handleAskSession)
		r.Get("/model", m.handleGetSessionModel)
		r.Put("/model", m.handleSetSessionModel)
		r.Get("/l2/{id}/model", m.handleGetL2SessionModel)
		r.Put("/l2/{id}/model", m.handleSetL2SessionModel)
		r.Post("/upload", m.handleUploadFile)
		r.Get("/transcript", m.handleSessionTranscript)
		r.Post("/cancel", m.handleCancelSession)
		r.Post("/clear", m.handleClearSession)
		r.Post("/compact", m.handleCompactSession)
		r.Post("/rewind", m.handleRewindSession)
		r.Post("/delete", m.handleDeleteSessionMessages)
		r.Get("/list", m.handleListSessions)
		r.Get("/groups", m.handleListL2Groups)
		r.Post("/l2", m.handleCreateL2Session)
		r.Delete("/l2/{id}", m.handleDeleteL2Session)
		r.Get("/l2/{id}/changes", m.handleGetSessionChanges)
		r.Get("/l2/{id}/changes/diff", m.handleGetSessionChangeDiff)
	})

	// Health check
	r.Get("/healthz", m.handleHealth)
	r.Get("/auth/callback", m.handleChatGPTCallback)
	r.Get("/api/runtime-config", m.handleRuntimeConfig)
	r.Get("/api/commands", m.handleListCommands)

	// Live agents status endpoint
	r.Get("/api/agents/live", m.handleGetLiveAgents)

	// Global rules CRUD for L1 agent
	r.Get("/api/agents/l1/global-rules", m.handleListGlobalRules)
	r.Get("/api/agents/l1/global-rules/{filename}", m.handleGetGlobalRule)
	r.Put("/api/agents/l1/global-rules/{filename}", m.handleSaveGlobalRule)
	r.Delete("/api/agents/l1/global-rules/{filename}", m.handleDeleteGlobalRule)

	// User profile (user.md), AI-assisted drafting, and Soul reset for the L1 agent
	r.Get("/api/agents/l1/user-profile", m.handleGetUserProfile)
	r.Put("/api/agents/l1/user-profile", m.handleUpdateUserProfile)
	r.Post("/api/agents/l1/user-profile/draft", m.handleDraftUserProfile)
	r.Post("/api/agents/l1/user-profile/patch", m.handlePatchUserProfile)
	r.Post("/api/agents/l1/user-profile/undo", m.handleUndoUserProfile)
	r.Post("/api/agents/l1/learned-rules/undo", m.handleUndoLearnedRules)
	r.Post("/api/agents/l1/soul/reset", m.handleResetSoul)
	r.Post("/api/agents/l1/style/reset", m.handleResetStyle)
	r.Get("/api/agents/l1/persona-state", m.handleGetPersonaState)
	r.Post("/api/agents/l1/persona-state/reset", m.handleResetPersonaState)
	r.Post("/api/agents/l1/persona-state/refresh", m.handleRefreshPersonaState)

	// Agent config/profile routes (specific sub-paths registered before {name} catch-all)
	r.Get("/api/agents/{id}/profile", m.handleGetAgentProfile)
	r.Put("/api/agents/{id}/profile", m.handleUpdateAgentProfile)
	r.Get("/api/agents/{id}/config", m.handleGetAgentConfig)
	r.Put("/api/agents/{id}/config", m.handleUpdateAgentConfig)

	// Agent CRUD (DB-backed; registered after specific sub-paths to avoid conflicts)
	r.Get("/api/agents", m.handleListAgents)
	r.Post("/api/agents", m.handleCreateAgent)
	r.Get("/api/agents/{name}", m.handleGetAgent)
	r.Put("/api/agents/{name}", m.handleUpdateAgent)
	r.Delete("/api/agents/{name}", m.handleDeleteAgent)

	// Teams CRUD (DB-backed with file fallback for GET)
	r.Get("/api/builtin-teams", m.handleListBuiltinTeams)
	r.Post("/api/builtin-teams/install", m.handleInstallBuiltinTeams)
	r.Get("/api/teams", m.handleListTeams)
	r.Post("/api/teams", m.handleCreateTeam)
	r.Get("/api/teams/{name}", m.handleGetTeam)
	r.Put("/api/teams/{name}", m.handleUpdateTeam)
	r.Delete("/api/teams/{name}", m.handleDeleteTeam)

	m.registerPreviewRoutes(r)
	m.registerHarnessRoutes(r)

	// Projects CRUD (DB-backed)
	r.Route("/api/projects", func(r chi.Router) {
		r.Get("/", m.handleListProjects)
		r.Post("/", m.handleCreateProject)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", m.handleGetProject)
			r.Put("/", m.handleUpdateProject)
			r.Delete("/", m.handleDeleteProject)
			r.Get("/branches", m.handleGetProjectBranches)
		})
	})

	// Config routes
	r.Route("/api/config", func(r chi.Router) {
		r.Get("/", m.handleGetConfig)
		r.Get("/yaml", m.handleGetConfigYAML)

		// File-backed providers & models endpoints
		r.Route("/providers", func(r chi.Router) {
			r.Get("/", m.handleListProviders)
			r.Post("/", m.handleCreateProvider)
			r.Route("/{id}", func(r chi.Router) {
				r.Put("/", m.handleUpdateProvider)
				r.Delete("/", m.handleDeleteProvider)
				r.Get("/remote-models", m.handleListProviderRemoteModels)
				r.Get("/chatgpt/status", m.handleChatGPTStatus)
				r.Get("/chatgpt/models", m.handleChatGPTModels)
				r.Post("/chatgpt/login", m.handleChatGPTLogin)
				r.Post("/chatgpt/logout", m.handleChatGPTLogout)
			})
		})

		r.Route("/models", func(r chi.Router) {
			r.Get("/", m.handleListModels)
			r.Post("/", m.handleCreateModel)
			r.Route("/{providerId}", func(r chi.Router) {
				r.Route("/{modelId}", func(r chi.Router) {
					r.Put("/", m.handleUpdateModel)
					r.Delete("/", m.handleDeleteModel)
				})
			})
		})

		r.Route("/model-routes", func(r chi.Router) {
			r.Get("/", m.handleGetModelRoutes)
			r.Put("/", m.handleUpdateModelRoutes)
		})

		r.Route("/tools", func(r chi.Router) {
			r.Get("/", m.handleGetToolsConfig)
			r.Put("/", m.handleUpdateToolsConfig)
			r.Patch("/", m.handlePatchToolsConfig)
		})

		r.Route("/qqbots", func(r chi.Router) {
			r.Get("/", m.handleGetQQBotsConfig)
			r.Put("/", m.handleUpdateQQBotsConfig)
		})

		r.Route("/wechat-bots", func(r chi.Router) {
			r.Get("/", m.handleGetWechatBotsConfig)
			r.Put("/", m.handleUpdateWechatBotsConfig)
			r.Delete("/{accountID}", m.handleDeleteWechatBotConfig)
		})

		r.Route("/wecom-bots", func(r chi.Router) {
			r.Get("/", m.handleGetWecomBotsConfig)
			r.Put("/", m.handleUpdateWecomBotsConfig)
			r.Delete("/{accountID}", m.handleDeleteWecomBotConfig)
		})
		r.Route("/telegram-bots", func(r chi.Router) {
			r.Get("/", m.handleGetTelegramBotsConfig)
			r.Put("/", m.handleUpdateTelegramBotsConfig)
			r.Delete("/{accountID}", m.handleDeleteTelegramBotConfig)
		})

		r.Route("/lspmcp", func(r chi.Router) {
			r.Get("/", m.handleGetLSPMCPConfig)
			r.Put("/", m.handleUpdateLSPMCPConfig)
		})

		r.Route("/classifier", func(r chi.Router) {
			r.Get("/", m.handleGetClassifierConfig)
			r.Put("/", m.handleUpdateClassifierConfig)
			r.Get("/status", m.handleClassifierStatus)
			r.Post("/actions", m.handleClassifierAction)
		})

		r.Route("/embedding", func(r chi.Router) {
			r.Get("/", m.handleGetEmbeddingConfig)
			r.Put("/", m.handleUpdateEmbeddingConfig)
			r.Get("/status", m.handleEmbeddingStatus)
			r.Post("/actions", m.handleEmbeddingAction)
		})

		r.Route("/session", func(r chi.Router) {
			r.Get("/", m.handleGetSessionConfig)
			r.Put("/", m.handleUpdateSessionConfig)
		})

		r.Route("/speech", func(r chi.Router) {
			r.Get("/", m.handleGetSpeechConfig)
			r.Put("/", m.handleUpdateSpeechConfig)
			r.Get("/status", m.handleGetSpeechStatus)
			r.Post("/install", m.handleInstallSpeech)
		})
	})

	r.Route("/api/channels/wechat", func(r chi.Router) {
		r.Post("/login", m.handleStartWechatLogin)
		r.Get("/login/{sessionID}", m.handleGetWechatLogin)
		r.Post("/login/{sessionID}/verification", m.handleSubmitWechatVerification)
		r.Delete("/login/{sessionID}", m.handleCancelWechatLogin)
	})

	// Tools & Skills routes
	r.Get("/api/tools", m.handleListTools)
	r.Route("/api/skills", func(r chi.Router) {
		r.Get("/", m.handleListSkills)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", m.handleGetSkillDetail)
			r.Get("/files", m.handleGetSkillFiles)
		})
	})

	// Cron routes
	r.Route("/api/cron", func(r chi.Router) {
		r.Get("/", m.handleListCronTasks)
		r.Post("/", m.handleCreateCronTask)
		r.Route("/{id}", func(r chi.Router) {
			r.Put("/", m.handleUpdateCronTask)
			r.Delete("/", m.handleDeleteCronTask)
			r.Get("/history", m.handleListCronHistory)
			r.Get("/history/{execID}", m.handleGetCronHistory)
		})
	})

	// Errand routes
	r.Route("/api/errands", func(r chi.Router) {
		r.Get("/", m.handleListErrands)
		r.Post("/", m.handleCreateErrand)
		r.Get("/settings", m.handleGetErrandSettings)
		r.Put("/settings", m.handleUpdateErrandSettings)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", m.handleGetErrand)
			r.Put("/", m.handleUpdateErrand)
			r.Delete("/", m.handleDeleteErrand)
			r.Get("/events", m.handleListErrandEvents)
			r.Post("/status", m.handleErrandStatus)
			r.Post("/comments", m.handleErrandComment)
			r.Post("/merge", m.handleErrandMerge)
			r.Post("/push", m.handleErrandPush)
			r.Delete("/worktree", m.handleErrandRemoveWorktree)
		})
	})

	// Stats routes
	r.Route("/api/stats", func(r chi.Router) {
		r.Get("/tokens", m.handleGetTokenStats)
		r.Get("/router", m.handleGetRouterStats)
		r.Get("/classifier", m.handleGetClassifierStats)
		r.Get("/teams", m.handleGetTeams)
		r.Get("/overview", m.handleGetStatsOverview)
		r.Get("/breakdowns", m.handleGetStatsBreakdowns)
		r.Get("/events", m.handleGetStatsEvents)
		r.Get("/filters", m.handleGetStatsFilters)
		r.Get("/activity", m.handleGetStatsActivity)
	})

	// MCP config routes
	r.Get("/api/mcp", m.handleGetMCPConfig)
	r.Patch("/api/mcp", m.handleUpdateMCPConfig)
	r.Get("/api/mcp/available", m.handleGetAvailableMCPServers)

	// File routes (read-only access to plan directory and team workspaces)
	r.Get("/api/files/content", m.handleGetFileContent)
	r.Get("/api/files/list", m.handleListFiles)
	r.Post("/api/files/toggle-checkbox", m.handleToggleCheckbox)
	r.Post("/api/files/save", m.handleSaveFile)

	// Static file server for embedded web UI (catch-all: only unmatched paths).
	// SPA fallback: if the path does not exist in the embedded FS,
	// serve index.html so React Router can handle client-side routing.
	webFileServer := http.FileServer(http.FS(m.webFS))
	statusFileServer := http.FileServer(http.FS(m.statusFS))
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" || r.URL.Path == "/ws" {
			m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "route not found"})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/status") && m.frontendMode != FrontendWeb {
			path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/status"), "/")
			if path != "" {
				if info, err := fs.Stat(m.statusFS, path); err == nil && !info.IsDir() {
					r.URL.Path = "/" + path
					statusFileServer.ServeHTTP(w, r)
					return
				}
			}
			if isStaticAssetPath("/" + path) {
				http.NotFound(w, r)
				return
			}
			r.URL.Path = "/"
			statusFileServer.ServeHTTP(w, r)
			return
		}
		if m.frontendMode == FrontendStatus {
			http.Redirect(w, r, "/status/", http.StatusTemporaryRedirect)
			return
		}
		if m.frontendMode == FrontendNone {
			m.writeJSON(w, http.StatusNotFound, map[string]string{"error": "route not found"})
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if info, err := fs.Stat(m.webFS, path); err == nil && !info.IsDir() {
				webFileServer.ServeHTTP(w, r)
				return
			}
		}
		if isStaticAssetPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		r.URL.Path = "/"
		webFileServer.ServeHTTP(w, r)
	})

	return m
}

// ServeHTTP implements http.Handler. Preview hostnames (p-<id>.*) never
// reach the console routes: they are proxied, or answered with a status page.
func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if id, ok := preview.ParseHost(r.Host); ok {
		if m.previews == nil {
			http.NotFound(w, r)
			return
		}
		m.previews.ServePreview(w, r, id)
		return
	}
	m.mux.ServeHTTP(w, r)
}

// Close closes any resources held by the Mux (e.g., the access logger).
func (m *Mux) Close() error {
	if m.storage != nil {
		m.storage.Close()
	}
	if m.wechatLogin != nil {
		m.wechatLogin.Close()
	}
	if m.accessLogger != nil {
		return m.accessLogger.Close()
	}
	return nil
}

// ─── Health ─────────────────────────────────────────────────────────────────

func (m *Mux) handleHealth(w http.ResponseWriter, _ *http.Request) {
	m.writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "work_dir": m.workDir})
}

// handleRuntimeConfig is intentionally tiny: browsers need only the backend
// origin when the Web Console is served by the standalone `web` command.
// Embedded `start` uses an empty value to signal same-origin requests.
func (m *Mux) handleRuntimeConfig(w http.ResponseWriter, _ *http.Request) {
	m.writeJSON(w, http.StatusOK, map[string]string{"backend_url": ""})
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func (m *Mux) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	data, err := json.Marshal(payload)
	if err != nil {
		if m.log != nil {
			m.log.ErrorContext(context.Background(), logger.CatHTTP, "writeJSON marshal failed", "err", err.Error())
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
	_, _ = w.Write([]byte("\n"))
}

// corsMiddleware permits the local Vite and standalone Web Console origins.
// External origins are passed through without CORS headers so a reverse proxy
// can apply its own deployment policy.
func (m *Mux) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Add("Vary", "Origin")
		if isLoopbackOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, If-None-Match, X-SoloQueue-Account-Mutation")
			w.Header().Set("Access-Control-Expose-Headers", "ETag")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// sameOriginWriteGuard rejects state-changing requests sent by a page on
// another origin. CORS keeps such pages from reading responses, but a simple
// request (a form post, text/plain fetch) is still delivered with the
// browser's cookies. Preview hostnames share the console's site, so a page
// served there would otherwise be able to drive the console through the
// ingress login cookie. Requests without Origin (curl, server-side clients)
// and from the same host or loopback pass.
func sameOriginWriteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" || isLoopbackOrigin(origin) {
			next.ServeHTTP(w, r)
			return
		}
		if u, err := url.Parse(origin); err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "cross-origin request rejected", http.StatusForbidden)
	})
}

// maxBodyMiddleware limits the request body size to maxBytes.
// Returns 413 Payload Too Large if the body exceeds the limit.
func maxBodyMiddleware(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}
