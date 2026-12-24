package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/assets"
	"github.com/xiaobaitu/soloqueue/internal/channel/wechat"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/cron"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/preview"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/runtime"
	"github.com/xiaobaitu/soloqueue/internal/server"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/storage"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

func mcpLoaderFromRT(rt *runtime.Stack) *mcp.Loader {
	if rt.MCPManager == nil {
		return nil
	}
	return rt.MCPManager.Loader()
}

func installChannelConfigReload(
	cfg *config.GlobalService,
	reloadQQ func(config.Settings),
	reloadWechat func(config.Settings),
	reloads ...func(config.Settings),
) {
	cfg.SetOnCommitted(func(candidate config.Settings) {
		reloadQQ(candidate)
		reloadWechat(candidate)
		for _, reload := range reloads {
			reload(candidate)
		}
	})
}

func ServeCmd(version string) *cobra.Command {
	return serveCmd("serve", version, server.FrontendStatus)
}

// StartCmd runs the same runtime assembly as serve, but exposes both browser
// bundles from the one listener.
func StartCmd(version string) *cobra.Command { return serveCmd("start", version, server.FrontendStart) }

func serveCmd(use, version string, frontendMode server.FrontendMode) *cobra.Command {
	var host string
	var port int
	var verbose bool
	cmd := &cobra.Command{
		Use:   use,
		Short: "Start the local HTTP/WebSocket server",
		RunE: func(cmd *cobra.Command, args []string) error {
			host = strings.TrimSpace(host)
			if host == "" {
				return fmt.Errorf("host must not be empty")
			}

			workDir, err := config.DefaultWorkDir()
			if err != nil {
				return err
			}

			cfg, err := config.Init(workDir)
			if err != nil {
				return fmt.Errorf("init config: %w", err)
			}

			releaseStoragePolicy := storage.InstallWriterPolicies(workDir, func() config.StorageConfig { return cfg.Get().EffectiveStorage() })
			defer releaseStoragePolicy()

			log, err := runtime.InitLogger(workDir, cfg, verbose)
			if err != nil {
				return fmt.Errorf("init logger: %w", err)
			}
			defer log.Close()

			log.Info(logger.CatApp, "soloqueue serve starting",
				"host", host, "port", port, "version", version)

			if tools.IsRTKEnabled() {
				log.Info(logger.CatApp, "RTK command is available; Bash tool will compress outputs using RTK")
			} else {
				log.Info(logger.CatApp, "RTK command is not available or platform not supported; Bash tool output compression disabled")
			}

			cfg.SetLogger(log)

			settings := cfg.Get()

			rt, err := runtime.Build(workDir, cfg, log)
			if err != nil {
				return err
			}
			defer rt.Shutdown()

			factory := session.BuildFactory(rt, workDir, cfg, settings.Log.Console)
			// Every resident session publishes its live transcript here from the
			// first request; WebSocket subscriptions and snapshots read it.
			transcripts := transcript.NewRegistry(transcript.DefaultConfig())
			mgr := session.NewSessionManager(factory, log)
			mgr.SetTranscriptRegistry(transcripts)
			mgr.SetRunWatch(rt.RunWatch)
			mgr.SetAgentRegistry(rt.AgentRegistry)
			session.Version = version
			mgr.SetRouter(session.BuildRouterFunc(rt))
			mgr.SetModelLookup(session.ModelLookupForStack(rt))
			mgr.SetDefaultModelLookup(session.DefaultModelLookupForStack(rt))
			mgr.SetMemoryHook(session.BuildMemoryHook(rt))
			mgr.SetMemoryManager(rt.MemoryManager)
			mgr.SetVisionDescriber(session.BuildVisionDescriber(cfg, log, rt.RunWatch))
			mgr.SetChannelMetadataStore(rt.SharedDB)
			mgr.SetIdleReaper(30*time.Minute, 200000)
			mgr.SetPersonaStatePath(filepath.Join(workDir, "persona", "roles", "state.md"))
			mgr.SetPersonaReflection(rt.ReadLLMClient(), "", "", func() string { return prompt.ReadSoulName(rt.PromptCfg) })
			mgr.SetPersonaModelSource(rt.BackgroundModel)

			// Initialize Scheduled Tasks (Cron & Timers) system
			cronStore := cron.NewDBStore(rt.SharedDB)
			builder := session.NewBuilder(rt, workDir, cfg, settings.Log.Console)
			// ── L2 Session Store ──
			l2Store := session.NewL2SessionStore(builder, workDir, log)
			l2Store.SetTranscriptRegistry(transcripts)
			l2Store.SetChannelMetadataStore(rt.SharedDB)
			cronScheduler := cron.NewScheduler(cronStore, cronSessionManagerWrapper{
				mgr:     mgr,
				builder: builder,
				l2Store: l2Store,
				workDir: workDir,
			}, log)
			cronScheduler.SetModelResolver(cronModelResolver(cfg))
			cronScheduler.SetModelValidator(cronModelValidator(cfg))

			if err := cronScheduler.Start(context.Background()); err != nil {
				return fmt.Errorf("start cron scheduler: %w", err)
			}
			defer cronScheduler.Stop()

			// Wire channel notification routing into the scheduler.
			cronScheduler.SetWorkDir(workDir)
			cronStore.SetWorkDir(workDir)
			cronStore.SetLogf(func(format string, args ...any) {
				log.Warn(logger.CatApp, fmt.Sprintf(format, args...))
			})

			// Wire the cron store and scheduler into tools configuration
			toolsCfg := rt.ReadToolsCfg()
			toolsCfg.CronStore = cronStore
			toolsCfg.CronScheduler = cronScheduler

			// Errands: the list, its project/team directory and settings are
			// shared; only the interactive L1 registers manage_errands.
			errandStore := errand.NewStore(rt.SharedDB)
			errandDir := &errand.Directory{Teams: rt.TeamStore}
			errandStore.SetProjectChecker(errandDir.CheckProject)
			// One instance serializes git work per repository for both the
			// Runner and the merge / push / cleanup endpoints.
			errandWorktrees := errand.NewWorktrees(filepath.Join(workDir, "worktrees"))

			// Previews map p-<id> hostnames to local dev servers. Processes
			// started by agents end with SoloQueue; manual mappings persist.
			previews, err := preview.NewManager(context.Background(), preview.Options{
				LogDir:        filepath.Join(workDir, "logs", "previews"),
				Store:         preview.NewSQLStore(rt.SharedDB),
				ReservedPorts: []int{port},
				Logger:        log.Slog(),
			})
			if err != nil {
				return fmt.Errorf("start previews: %w", err)
			}
			defer previews.Shutdown()
			errandWorktrees.SetBeforeRemove(func(path string) {
				previews.StopUnder(path)
				rt.Harnesses.StopUnder(path)
			})
			toolsCfg.Previews = previews
			toolsCfg.PreviewConsolePort = port
			toolsCfg.ErrandStore = errandStore
			toolsCfg.ErrandDirectory = errandDir
			toolsCfg.ErrandSettings = cfg
			rt.SetToolsCfg(toolsCfg)
			rt.AgentFactory.SetToolsConfig(toolsCfg)

			l1Session, err := mgr.Init(context.Background(), "")
			if err != nil {
				return fmt.Errorf("init session: %w", err)
			}
			l1Session.SetL1NotifyChannelPath(filepath.Join(workDir, "persona", "roles", "channels.yaml"))

			// ── Daily memory flush (midnight) ──
			if rt.MemoryManager != nil {
				flusher := session.NewDailyMemoryFlusher(mgr, rt.MemoryEngine, log)
				go flusher.Run(context.Background())
			}

			// ── Messaging channel integrations ──
			qqBotManager := NewQQBotManager(cfg, mgr, l2Store, rt, workDir, version, log, rt.SupervisorsSnapshot, rt.AgentRegistry)
			wechatBotManager := NewWechatBotManager(cfg, mgr, l2Store, rt, workDir, version, log, rt.SupervisorsSnapshot, rt.AgentRegistry)
			telegramBotManager := NewTelegramBotManager(cfg, mgr, l2Store, rt, workDir, version, log, rt.SupervisorsSnapshot, rt.AgentRegistry)
			wecomBotManager := NewWecomBotManager(cfg, mgr, l2Store, rt, workDir, version, log, rt.SupervisorsSnapshot, rt.AgentRegistry)
			qqBotManager.Reload()
			wechatBotManager.Reload()
			telegramBotManager.Reload()
			wecomBotManager.Reload()
			installChannelConfigReload(cfg, qqBotManager.ReloadWithSettings, wechatBotManager.ReloadWithSettings, telegramBotManager.ReloadWithSettings, wecomBotManager.ReloadWithSettings)
			wechatLoginManager := wechat.NewLoginManager(
				wechat.NewClient(wechat.Config{Version: version, BotAgent: "SoloQueue/" + version}),
				&wechatCredentialStore{cfg: cfg, version: version},
			)
			defer wechatLoginManager.Close()

			rootCtx, stop := signal.NotifyContext(context.Background(),
				os.Interrupt, syscall.SIGTERM)
			defer stop()

			rebuildPrompt := func() error {
				if rt.TeamStore != nil {
					if err := rt.ReloadFromTeamStore(); err != nil {
						log.Warn(logger.CatApp, "reload from teamstore failed during prompt rebuild", "err", err.Error())
					}
				}
				leaders, err := prompt.LoadLeaders(filepath.Join(workDir, "agents"), rt.Groups)
				if err != nil {
					leaders = rt.Leaders
				}
				planDir, _ := config.PlanDir()
				memoryDir := filepath.Join(workDir, "memory")
				newPrompt, err := rt.PromptCfg.BuildPrompt(leaders, rt.Groups, memoryDir, memoryDir, planDir, rt.L1MCPServers())
				if err != nil {
					return err
				}
				rt.SetSystemPrompt(newPrompt)
				return nil
			}
			reloadTeamCatalog := installL1PromptReload(rt, builder, mgr.Session, rebuildPrompt)

			// Create RuntimeMetrics (shared by Mux + Hub) for serve mode.
			listenAddr := net.JoinHostPort(host, fmt.Sprint(port))
			listener, err := net.Listen("tcp", listenAddr)
			if err != nil {
				return fmt.Errorf("listen %s: %w", listenAddr, err)
			}
			actualAddr := listener.Addr().String()
			runtimeMetrics := &server.RuntimeMetrics{HTTPAddr: actualAddr}
			fmt.Println(actualAddr)
			mux := server.NewMux(workDir, log,
				server.WithFrontendMode(frontendMode),
				server.WithRegistry(rt.AgentRegistry),
				server.WithSessionManager(mgr),
				server.WithL2SessionStore(l2Store),
				server.WithTranscriptRegistry(transcripts),
				server.WithSupervisors(rt.SupervisorsSnapshot),
				server.WithConfigService(cfg),
				server.WithWechatLoginManager(wechatLoginManager),
				server.WithWecomStatus(wecomBotManager.Status),
				server.WithRuntimeMetrics(runtimeMetrics),
				server.WithTemplates(rt.AllTemplates),
				server.WithGroupsDir(filepath.Join(workDir, "groups")),
				server.WithToolsConfig(&rt.ToolsCfg),
				server.WithSkillRegistry(rt.SkillRegistry),
				server.WithSkillDirs(map[string]string{"user": filepath.Join(workDir, "skills")}),
				server.WithAgentsDir(filepath.Join(workDir, "agents")),
				server.WithPromptRebuild(reloadTeamCatalog),
				server.WithTeamCatalogReload(reloadTeamCatalog),
				server.WithMCPLoader(mcpLoaderFromRT(rt)),
				server.WithMCPManager(rt.MCPManager),
				server.WithTeamStore(rt.TeamStore),
				server.WithOnConfigChange(func(candidate config.Settings) error {
					return rt.OnSettingsChange(candidate)
				}),
				server.WithSharedDB(rt.SharedDB),
				server.WithErrands(errandStore, errandDir),
				server.WithErrandWorktrees(errandWorktrees),
				server.WithPreviews(previews),
				server.WithHarnesses(rt.Harnesses.Procs),
				server.WithEmbeddingManager(rt.Embedding),
				server.WithClassifierManager(rt.Classifier),
				server.WithPersonaRefresh(mgr.ReflectNow),
				server.WithProfileEvidence(server.ProfileEvidenceFromEngine(func() *engine.Engine { return rt.MemoryEngine })),
				server.WithProfileLLM(func(ctx context.Context, system, user string) (string, error) {
					model := rt.BackgroundModel()
					if model.IsZero() {
						return "", server.ErrProfileLLMUnavailable
					}
					req := agent.LLMRequest{
						Messages: []agent.LLMMessage{
							{Role: "system", Content: system},
							{Role: "user", Content: user},
						},
						MaxTokens:   1024,
						Temperature: 0.0,
					}
					model.Apply(&req)
					resp, err := rt.ReadLLMClient().Chat(ctx, req)
					if err != nil {
						return "", err
					}
					return resp.Content, nil
				}),
			)

			// Create and start WebSocket Hub for real-time state updates.
			wsHub := server.NewHub(mux)
			mux.SetHub(wsHub)
			go wsHub.Run()

			// Errand changes refresh every client's list and status bars.
			errandStore.OnChange(wsHub.BroadcastErrandChange)
			previews.SetOnChange(wsHub.BroadcastPreviewsChanged)

			// The Runner keeps doing errands moving in their own worktree and
			// L2 session. It reads the settings on every tick.
			errandRepo := func(ctx context.Context, projectID string) (errand.ProjectInfo, error) {
				p, err := errandDir.Project(ctx, projectID)
				if err != nil {
					return errand.ProjectInfo{}, err
				}
				return errand.ProjectInfo{Path: p.Path, Setup: p.WorktreeSetup}, nil
			}
			// A follow-up in an errand session whose worktree was removed
			// (merged, cleaned up) rebuilds it from the kept branch.
			l2Store.SetWorkDirReviver(func(ctx context.Context, id string) error {
				_, err := errand.ReviveSessionWorktree(ctx, errandStore, errandWorktrees, errandRepo, id)
				if errors.Is(err, errand.ErrNotFound) {
					return nil // not an errand session: report the missing directory
				}
				return err
			})
			errandRunner := errand.NewRunner(errand.RunnerOptions{
				Store:     errandStore,
				Host:      session.NewErrandHost(l2Store),
				Worktrees: errandWorktrees,
				Repo:      errandRepo,
				SessionInUse: func(id string) bool {
					last := l2Store.LastActive(id)
					return !last.IsZero() && time.Since(last) < time.Hour
				},
				Settings: func() errand.RunnerSettings {
					c := cfg.Get().Errands.Normalized()
					schedule, err := c.Schedule()
					if err != nil {
						return errand.RunnerSettings{}
					}
					ttl, err := time.ParseDuration(c.CancelledWorktreeTTL)
					if err != nil {
						ttl = 7 * 24 * time.Hour
					}
					return errand.RunnerSettings{
						Enabled:      c.Enabled,
						InHours:      schedule.Contains,
						MaxParallel:  c.MaxParallel,
						StallRounds:  c.StallRounds,
						CancelledTTL: ttl,
					}
				},
				Logger: log.Slog(),
			})
			errandRunner.Start()

			// The Dispatcher triages inbox errands and answers or escalates
			// blocked ones in headless sessions; the user hears about every
			// errand that starts waiting for them.
			errandDispatcher := errand.NewDispatcher(errand.DispatcherOptions{
				Store:   errandStore,
				Host:    session.NewErrandDispatchHost(builder, errandStore, errandDir),
				Catalog: errandDir.Catalog,
				Settings: func() errand.DispatcherSettings {
					c := cfg.Get().Errands.Normalized()
					schedule, err := c.Schedule()
					if err != nil {
						return errand.DispatcherSettings{}
					}
					interval, err := time.ParseDuration(c.DispatchInterval)
					if err != nil {
						interval = 10 * time.Minute
					}
					return errand.DispatcherSettings{Enabled: c.Enabled, InHours: schedule.Contains, Interval: interval}
				},
				NeedsUser: func(e *errand.Errand, question string) {
					wsHub.SendCodedNotification("errand", "warning", e.Title, "This errand needs you: "+question, "errand_needs_user", question)
					if l1 := mgr.Session(); l1 != nil {
						text := fmt.Sprintf("Errand \"%s\" needs you: %s", e.Title, question)
						if err := l1.SendViaChannel(context.Background(), text); err != nil {
							log.Debug(logger.CatApp, "errand: notification not sent to channel", "errand", e.ID, "err", err.Error())
						}
					}
				},
				Logger: log.Slog(),
			})
			errandDispatcher.Start()

			// Wire cron task start/complete notifications to WebSocket.
			cronScheduler.OnTaskStart = func(taskID, taskTitle string) {
				wsHub.SendNotification("cron", "info", taskTitle, "Starting execution...")
			}
			cronScheduler.OnTaskComplete = func(taskID, taskTitle string, success bool, summary string) {
				lv := "error"
				if success {
					lv = "success"
				}
				wsHub.SendNotification("cron", lv, taskTitle, summary)
			}

			cronScheduler.OnDeliveryFailed = func(taskID, taskTitle, code, detail string) {
				wsHub.SendCodedNotification("cron-delivery", "warning", taskTitle, "Result was not delivered: "+detail, code, detail)
			}

			// Wire onChange callbacks so Registry changes trigger WebSocket broadcasts.
			runtimeMetrics.SetOnChange(wsHub.Notify)
			rt.AgentRegistry.SetOnChange(wsHub.Notify)

			// Wire onStateChange so every agent state transition triggers a broadcast.
			rt.AgentRegistry.SetOnRegister(func(a *agent.Agent) {
				runtimeMetrics.StartAgentWatch(a)
				a.SetOnStateChange(func(s agent.State) { wsHub.Notify() })
			})
			rt.AgentRegistry.SetOnUnregister(runtimeMetrics.StopAgentWatch)
			for _, a := range rt.AgentRegistry.List() {
				runtimeMetrics.StartAgentWatch(a)
				a.SetOnStateChange(func(s agent.State) { wsHub.Notify() })
			}

			// Periodically sync context window metrics to the WebSocket hub (10s).
			go func() {
				ticker := time.NewTicker(10 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-rootCtx.Done():
						return
					case <-ticker.C:
						cur, maxTokens := 0, 0
						if s := mgr.Session(); s != nil && s.CW() != nil {
							cur, maxTokens, _ = s.CW().TokenUsage()
						}
						if maxTokens > 0 {
							runtimeMetrics.SetCtxwin(cur, maxTokens)
						}
					}
				}
			}()
			// Detect parent process death so the server exits when the IDE
			// (or launcher) that spawned it is terminated.
			initialPPID := os.Getppid()
			if initialPPID > 1 {
				go func() {
					ticker := time.NewTicker(2 * time.Second)
					defer ticker.Stop()
					for {
						select {
						case <-rootCtx.Done():
							return
						case <-ticker.C:
							if isParentDead(initialPPID) {
								log.Info(logger.CatApp, "Parent process terminated, initiating shutdown")
								stop()
								return
							}
						}
					}
				}()
			}

			srv := &http.Server{Handler: mux}

			go func() {
				defer func() {
					if r := recover(); r != nil {
						log.Error(logger.CatApp, "shutdown goroutine panic recovered",
							"panic", fmt.Sprintf("%v", r))
					}
				}()
				<-rootCtx.Done()
				log.Info(logger.CatApp, "shutdown signal received")
				// Shutdown all messaging channel gateways.
				qqBotManager.Shutdown()
				wechatBotManager.Shutdown()
				telegramBotManager.Shutdown()
				wecomBotManager.Shutdown()
				wechatLoginManager.Close()
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				runnerCtx, cancelRunner := context.WithTimeout(shutdownCtx, 5*time.Second)
				errandDispatcher.Stop()
				errandRunner.Stop(runnerCtx)
				cancelRunner()
				_ = srv.Shutdown(shutdownCtx)
				mgr.Shutdown(5 * time.Second)
			}()

			if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
				return fmt.Errorf("http serve: %w", err)
			}
			log.Info(logger.CatApp, "soloqueue serve stopped")
			return nil
		},
	}

	cmd.Flags().StringVar(&host, "host", "127.0.0.1", "HTTP server host")
	cmd.Flags().IntVarP(&port, "port", "p", 57647, "HTTP server port (57647 = default, 0 = random)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "print logs to console (stderr)")
	return cmd
}

// WebCmd serves the standalone Web Console without constructing a backend
// runtime. The frontend calls --backend directly; no reverse proxy is used.
func WebCmd(version string) *cobra.Command {
	var port int
	var backendURL string
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Start the standalone Web Console",
		RunE: func(cmd *cobra.Command, args []string) error {
			listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				return fmt.Errorf("listen 127.0.0.1:%d: %w", port, err)
			}
			fmt.Println(listener.Addr().String())
			srv := &http.Server{Handler: server.NewWebHandler(assets.WebFS(), backendURL)}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			go func() {
				<-ctx.Done()
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(shutdownCtx)
			}()
			if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
				return fmt.Errorf("http serve: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&port, "port", "p", 57648, "Web server port (0 = random)")
	cmd.Flags().StringVar(&backendURL, "backend", "http://127.0.0.1:57647", "Backend URL used by the browser")
	_ = version // retained for command registration symmetry and future banner use
	return cmd
}

func VersionCmd(version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println(version)
		},
	}
}

type cronSessionManagerWrapper struct {
	mgr     *session.SessionManager
	builder *session.Builder
	l2Store *session.L2SessionStore
	workDir string
}

func (w cronSessionManagerWrapper) Session() cron.Session {
	s := w.mgr.Session()
	if s == nil {
		return nil
	}
	return s
}

// GetSession returns an isolated temporary session for each Cron run.
func (w cronSessionManagerWrapper) GetSession(ctx context.Context, teamID, taskID string) (cron.Session, bool, func(), error) {
	cronLogDir := filepath.Join(w.workDir, "logs", "cron", taskID)

	// Ensure the cron log directory exists.
	if err := os.MkdirAll(cronLogDir, 0755); err != nil {
		return nil, false, nil, fmt.Errorf("create cron log dir: %w", err)
	}

	if teamID == "" || strings.EqualFold(teamID, "L1") {
		l1Session, err := w.builder.BuildL1ForCron(ctx, taskID, cronLogDir)
		if err != nil {
			return nil, false, nil, fmt.Errorf("build L1 session for cron: %w", err)
		}
		return l1Session, true, w.newCronSessionCleanup(l1Session), nil
	}

	l2Session, err := w.builder.BuildL2ForCron(ctx, taskID, teamID, cronLogDir)
	if err != nil {
		return nil, false, nil, fmt.Errorf("build L2 session for cron: %w", err)
	}
	if w.l2Store != nil {
		w.l2Store.ApplyChannelSendersTo(teamID, l2Session)
	}

	cleanup := w.newCronSessionCleanup(l2Session)

	return l2Session, true, cleanup, nil
}

func (w cronSessionManagerWrapper) newCronSessionCleanup(cronSession *session.Session) func() {
	return newCronSessionCleanup(cronSession, w.builder.RT.AgentRegistry)
}

func newCronSessionCleanup(cronSession *session.Session, registry *agent.Registry) func() {
	if registry != nil {
		cronSession.SetAgentRegistry(registry)
	}
	return func() {
		cronSession.DisposeGeneration(5 * time.Second)
	}
}

// installL1PromptReload shares the resident-session refresh across profile saves,
// file watchers and Team catalog updates. A busy Session keeps its current prompt.
func installL1PromptReload(rt *runtime.Stack, builder *session.Builder, current func() *session.Session, rebuild func() error) func() error {
	var reloadMu sync.Mutex
	reload := func() error {
		reloadMu.Lock()
		defer reloadMu.Unlock()
		if err := rebuild(); err != nil {
			return err
		}
		rt.CfgMu.RLock()
		systemPrompt := rt.SystemPrompt
		rt.CfgMu.RUnlock()
		return builder.ReconcileL1TeamCatalog(current(), systemPrompt)
	}
	rt.OnPromptRebuild(reload)
	return reload
}
