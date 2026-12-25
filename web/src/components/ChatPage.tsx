import { useEffect, useRef, useState, useMemo, useCallback, useLayoutEffect } from "react";
import { useParams, useNavigate } from "react-router-dom";
import { useShallow } from "zustand/react/shallow";
import { ChatMessageView } from "@/components/ChatMessage";
import { sourceLayout } from "@/components/chat/messageSource";
import { CompactionStatusRows } from "@/components/chat/CompactionStatusRows";
import { ChatInput } from "@/components/ChatInput";
import { useChatStore, isDraftSessionId } from "@/stores/chatStore";
import { useChatStream } from "@/hooks/useChatStream";
import { useTranscript } from "@/hooks/useTranscript";
import { compactionEventRequests } from "@/lib/transcript/messages";
import { wsManager } from "@/lib/websocket";
import {
  PanelRight,
  Loader2,
  Activity,
  Bot,
  FolderOpen,
  Layers,
  Palette,
  FileText,
  Globe,
  Users,
} from "lucide-react";
import { useAgentStore } from "@/stores/agentStore";
import { runtimeSessionId, useRuntimeStore } from "@/stores/runtimeStore";
import { useConnectionStore } from "@/stores/connectionStore";

import { cn, pathsMatch } from "@/lib/utils";
import { useTranslation } from "@/lib/i18n";
import type { AgentInfo, Project, AgentResponse, SkillInfo, CompactionStatus } from "@/types";
import { useResizablePanes } from "@/hooks/useResizablePanes";
import { SessionInspectorPanel } from "./chat/SessionInspectorPanel";
import type { PreviewCommentSnapshot } from "@/types/annotation";
import { 
  listL2Groups, listProjects, getSkills, listAgents,
} from "@/lib/api";
import { isRetiredTeam, resolveNewChatContext } from "@/lib/projectTeams";
import { ChatDesignPanel } from "@/components/ChatDesignPanel";
import { ErrandStatusBar } from "@/components/chat/ErrandStatusBar";
import { AgentWorkingIndicator } from "@/components/chat/AgentWorkingIndicator";
import { AgentDock } from "@/components/chat/AgentDock";
import { AgentsInspector } from "@/components/chat/AgentsInspector";
import { AgentsDialog } from "@/components/chat/AgentsDialog";
import { DelegationFocusContext, type DelegationReveal } from "@/components/chat/delegationFocus";
import { useNow, useSessionDelegations } from "@/hooks/useSessionDelegations";
import { sortDelegations } from "@/lib/delegations";
import { useStickToBottom } from "@/hooks/useStickToBottom";
import { useMessageWindow } from "@/hooks/useMessageWindow";
import { useWorkspaceCapabilities } from "@/hooks/useWorkspaceCapabilities";
import { toast } from "sonner";
import {
  useInspectorStateStore,
  type InspectorSessionState,
} from "@/stores/inspectorStateStore";

const DEFAULT_INSPECTOR_SNAPSHOT = {
  open: false,
  tab: "files",
  selectedPlan: "",
  selectedAgent: "",
  panelWidth: 300,
} as const;

const EMPTY_COMPACTIONS: CompactionStatus[] = [];

export function ChatPage() {
  const { sessionId } = useParams<{ sessionId: string }>();
  const navigate = useNavigate();
  // Fine-grained subscriptions. The previous useChatStore() form subscribed
  // to the entire state object and re-rendered on every chat_chunk. We now
  // split it: useShallow on maps whose top-level value reference does not
  // change on chunk updates (streamingSessions/historyHasMore/historyLoading/
  // sessions), and a plain messages selector that re-renders on chunk (this
  // is unavoidable since the assistant message is growing per token), but
  // the per-message children short-circuit this cost via React.memo on
  // ChatMessageView — old messages keep their reference and skip rendering.
  const activeSessionId = useChatStore((s) => s.activeSessionId)
  const compactions = useChatStore((s) =>
    activeSessionId ? s.compactions?.[activeSessionId] ?? EMPTY_COMPACTIONS : EMPTY_COMPACTIONS
  )
  const streamingSessions = useChatStore(useShallow((s) => s.streamingSessions))
  const systemCommandSessions = useChatStore(useShallow((s) => s.systemCommandSessions))
  const delegatingSessions = useChatStore(useShallow((s) => s.delegatingSessions))
  const routeSessions = useChatStore(useShallow((s) => s.routeSessions))
  const activeRequests = useChatStore(useShallow((s) => s.activeRequests))
  const transcript = useTranscript(isDraftSessionId(activeSessionId) ? null : activeSessionId || null)
  const delegating = activeSessionId ? (delegatingSessions[activeSessionId] ?? false) : false
  const isSystemCommandRunning = activeSessionId ? (systemCommandSessions[activeSessionId] ?? false) : false
  const sessions = useChatStore(useShallow((s) => s.sessions))
  const drafts = useChatStore(useShallow((s) => s.drafts))
  // Model chosen on the welcome screen, before any chat exists.
  const pendingModel = useChatStore((s) => s.pendingModel)
  const sessionsLoading = useChatStore((s) => s.sessionsLoading)
  const sessionsLoaded = useChatStore((s) => s.sessionsLoaded)
  const setActiveSession = useChatStore((s) => s.setActiveSession)
  const createL2Session = useChatStore((s) => s.createL2Session)
  const deleteL2Session = useChatStore((s) => s.deleteL2Session)
  const touchSession = useChatStore((s) => s.touchSession)

  const { send, cancel } = useChatStream();
  const scrollRef = useRef<HTMLDivElement>(null);
  const { contentRef, followOutput, resetFollow, detachFollow, showReturnToLatest, jumpToLatest } = useStickToBottom({ scrollRef });
  const loadingMore = useRef(false);
  const streaming = activeSessionId ? !!streamingSessions[activeSessionId] : false;
  const connectionStatus = useRuntimeStore((s) => s.connectionStatus);
  const runtimeStatus = useRuntimeStore((s) => s.status);
  const sessionRuntime = useRuntimeStore((s) =>
    activeSessionId ? s.status?.sessions?.[activeSessionId] : undefined
  );
  const backendRunning = useConnectionStore((s) => s.backendStatus.running);
  const { t } = useTranslation();

  // macOS Inspector state
  const storedInspectorSnapshot = useInspectorStateStore((state) =>
    activeSessionId ? state.sessions[activeSessionId] : undefined,
  );
  const updateInspectorSession = useInspectorStateStore((state) => state.updateSession);
  const inspectorSnapshot = storedInspectorSnapshot ?? DEFAULT_INSPECTOR_SNAPSHOT;
  const showInspector = inspectorSnapshot.open;
  const inspectorTab = inspectorSnapshot.tab;

  const updateInspectorSnapshot = useCallback((patch: Partial<Omit<InspectorSessionState, 'lastActivity'>>) => {
    if (!activeSessionId) return;
    updateInspectorSession(activeSessionId, patch);
  }, [activeSessionId, updateInspectorSession]);
  const handleInspectorWidthChange = useCallback((width: number) => {
    updateInspectorSnapshot({ panelWidth: width });
  }, [updateInspectorSnapshot]);

  const toggleInspector = (open: boolean) => {
    useRuntimeStore.getState().setInspectorPanelWidth(open ? panelWidth : 0);
    updateInspectorSnapshot({ open });
  };
  const sidebarCollapsed = useRuntimeStore((s) => s.sidebarCollapsed);
  const isDesignMode = useRuntimeStore((s) => s.isDesignMode);
  const setDesignMode = useRuntimeStore((s) => s.setDesignMode);
  const workspaceCapabilities = useWorkspaceCapabilities();
  const designModeActive = isDesignMode && workspaceCapabilities.canUseDesignMode;
  const isSinglePaneDesign = designModeActive && workspaceCapabilities.designLayout === "single";

  // A persisted Design Mode must never survive into the Phone capability
  // boundary. This only changes the mode flag; design files and preview data
  // remain untouched.
  useEffect(() => {
    if (isDesignMode && !workspaceCapabilities.canUseDesignMode) {
      setDesignMode(false);
    }
  }, [isDesignMode, setDesignMode, workspaceCapabilities.canUseDesignMode]);

  // Design context exposed by ChatDesignPanel (used in handleSend)
  const designContextRef = useRef<{ activeDesignFile?: string; hasDrawings: boolean }>({ activeDesignFile: undefined, hasDrawings: false });
  const [designSelectedTarget, setDesignSelectedTarget] = useState<PreviewCommentSnapshot | null>(null);

  const {
    panelWidth,
    isResizing,
    splitContainerRef,
    handleResizeStart,
    containerWidth,
  } = useResizablePanes(
    designModeActive,
    activeSessionId,
    inspectorSnapshot.panelWidth,
    handleInspectorWidthChange,
  );

  const MIN_AREA_WIDTH = 200;

  const prevIsDesignModeRef = useRef(designModeActive);
  useEffect(() => {
    const wasDesignMode = prevIsDesignModeRef.current;
    prevIsDesignModeRef.current = designModeActive;
    if (wasDesignMode && !designModeActive) {
      updateInspectorSnapshot({ open: false });
      useRuntimeStore.getState().setInspectorPanelWidth(0);
    }
  }, [designModeActive, updateInspectorSnapshot]);

  // L2 redesign states
  const [l2Groups, setL2Groups] = useState<string[]>([]);
  const [groupsLoading, setGroupsLoading] = useState(true);
  const [groupsError, setGroupsError] = useState<string | null>(null);
  const [groupsReloadKey, setGroupsReloadKey] = useState(0);
  const [projects, setProjects] = useState<Project[]>([]);
  const [skills, setSkills] = useState<SkillInfo[]>([]);
  const [registeredAgents, setRegisteredAgents] = useState<AgentResponse[]>([]);

  const [selectedGroup, setSelectedGroup] = useState<string>("");
  const [selectedProjectPath, setSelectedProjectPath] = useState<string>("");
  // What a new chat of the selected team would run on.
  const teamHarness = registeredAgents.find((a) => a.is_leader && a.team_name === selectedGroup)?.harness;

  // Load L2 groups, projects, teams. We depend on backendRunning so a
  // mount that races ahead of backend readiness gets a second chance once
  // the health poll reports the backend is up — same pattern as SessionTree.
  // Without this, the welcome-screen selectors stay empty
  // until the user navigates away and back.
  useEffect(() => {
    let active = true;
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setGroupsLoading(true);
    setGroupsError(null);
    async function loadInitialData() {
      try {
        const [groupNames, projs, skillsResp, agentsResp] = await Promise.all([
          listL2Groups(),
          listProjects(),
          getSkills().catch(() => ({ skills: [], total: 0 })),
          listAgents().catch(() => []),
        ]);

        if (!active) return;

        setL2Groups(groupNames);
        setGroupsLoading(false);
        setProjects(projs);
        setSkills(skillsResp.skills || []);
        setRegisteredAgents(agentsResp);
      } catch (err) {
        console.error("Failed to load welcome screen options:", err);
        if (active) {
          setL2Groups([]);
          setGroupsError(t('chat.teamLoadFailed'));
          setGroupsLoading(false);
        }
      }
    }
    loadInitialData();
    return () => {
      active = false;
    };
  }, [backendRunning, groupsReloadKey, t]);

  const agentsData = useAgentStore((state) => state.agents);
  const teamsData = useAgentStore((state) => state.teams);
  const fetchLiveAgents = useAgentStore((state) => state.fetchLiveAgents);
  const fetchTeams = useAgentStore((state) => state.fetchTeams);

  useEffect(() => {
    fetchLiveAgents();
    fetchTeams();
  }, [fetchLiveAgents, fetchTeams]);

  // Only a route *change* may move the active session. Reacting to the store
  // instead made "new chat" revert itself: beginDraft() activates the fresh
  // placeholder first and navigate() lands one render later, so this effect saw
  // the previous chat in the route and switched back to it — which drops the
  // placeholder and leaves the composer's model selection with nowhere to go.
  const syncedRouteRef = useRef<string | null | undefined>(undefined);
  useEffect(() => {
    if (syncedRouteRef.current === sessionId) return;
    syncedRouteRef.current = sessionId;
    // "l1" is the shared general session: it has no chat row to select.
    setActiveSession(sessionId && sessionId !== "l1" ? sessionId : "");
  }, [sessionId, setActiveSession]);

  // Redirect stale persisted /chat/<id> routes once the sessions list has
  // settled — absence is authoritative only after a successful load, so a
  // failed startup fetch (backend still booting) never redirects. A placeholder
  // new chat is not on the server yet and must never be redirected away.
  useEffect(() => {
    if (!sessionId || sessionId === "l1" || sessionsLoading || !sessionsLoaded) return;
    if (isDraftSessionId(sessionId)) return;
    const known = sessions.some((s) => s.id === sessionId);
    if (!known) navigate("/chat", { replace: true });
  }, [sessionId, sessions, sessionsLoading, sessionsLoaded, navigate]);

  // currentMessages for the active session. The previous useChatStore()
  // subscription made this whole component re-render on every chat_chunk;
  // the per-message React.memo on ChatMessageView now prevents the old
  // messages from re-rendering, so this re-render is cheap.
  const currentMessages = transcript.messages;
  const activeSession = sessions.find((s) => s.id === activeSessionId);
  // Placeholder new chat: the backend has no session for it yet, so it carries
  // the group/project the user picked when they clicked "new chat", plus the
  // model chosen in the composer until the session exists.
  const activeDraft = drafts.find((s) => s.id === activeSessionId);
  const hasActiveSession = activeSession != null;

  const panelOpen = Boolean((showInspector && activeSession) || designModeActive);
  // The panel stays mounted while its width animates to 0; the content unmounts
  // after the 300ms transition so polling panels stop fetching.
  const [panelContentAlive, setPanelContentAlive] = useState(panelOpen);
  useEffect(() => {
    const t = setTimeout(() => setPanelContentAlive(panelOpen), panelOpen ? 0 : 320);
    return () => clearTimeout(t);
  }, [panelOpen]);
  const activeGroup = activeSession?.group ?? null;
  const activeProjectPath = activeSession?.project_path ?? null;
  const isL1Session = activeSessionId === "l1";
  // A session whose team was deleted stays readable as history but cannot run
  // another turn (the backend has no leader to start). Only decided once the
  // team list loaded successfully, so a slow or failed load never locks a chat.
  const retiredTeam =
    !isL1Session &&
    !!activeSession &&
    !groupsLoading &&
    !groupsError &&
    isRetiredTeam(activeSession.group, l2Groups);

  useEffect(() => {
    if (!activeSessionId || sessionsLoading || !sessionsLoaded || !activeSession) return;
    updateInspectorSession(activeSessionId, { projectPath: activeSession.project_path || "" });
  }, [activeSessionId, activeSession, sessionsLoading, sessionsLoaded, updateInspectorSession]);

  // Safety check: redirect away from plan tab if plans list becomes empty
  useEffect(() => {
    if (sessionsLoading || !sessionsLoaded || !activeSession) return;
    if (inspectorTab === "plan" && (!activeSession?.plans || activeSession.plans.length === 0)) {
      // Keep the inspector on an available tab when the plan list disappears.
      updateInspectorSnapshot({ tab: "files", selectedPlan: "" });
    }
  }, [activeSession, sessionsLoading, sessionsLoaded, inspectorTab, updateInspectorSnapshot]);

  // Sync selectors from active session when session changes
  useEffect(() => {
    if (activeSession) {
      // Session changes restore the session's saved selectors.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setSelectedGroup(activeSession.group || "");
      setSelectedProjectPath(activeSession.project_path || "");
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeSessionId]);





  // 768 = ChatGPT/Claude body column, plus 32 container padding and 40 avatar gutter
  const MESSAGE_MAX_W = 840;
  const messageMaxWidth = useMemo(() => {
    const panelVisible = (showInspector && activeSession) || designModeActive;
    const mainContentWidth =
      containerWidth - (panelVisible ? panelWidth + 4 : 0); // 4px = handle width
    if (mainContentWidth <= 0) return MESSAGE_MAX_W;
    return Math.max(
      MIN_AREA_WIDTH - 32,
      Math.min(mainContentWidth, MESSAGE_MAX_W),
    );
  }, [showInspector, designModeActive, activeSession, containerWidth, panelWidth]);

  // Sync selected group and project path when active session data changes
  useEffect(() => {
    if (hasActiveSession) {
      // Session data changes restore the current session's selectors.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setSelectedGroup(activeGroup || "");
      setSelectedProjectPath(activeProjectPath || "");
    } else if (activeDraft) {
      // An unstarted new chat keeps the context it was created in, so the first
      // message creates the session in the right group/project.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setSelectedGroup(activeDraft.group || l2Groups[0] || "");
      setSelectedProjectPath(activeDraft.project_path || "");
    } else {
      if (l2Groups.length > 0) {
        // The first available group is the fallback for a session without data.
        setSelectedGroup(l2Groups[0]);
      }
      setSelectedProjectPath("");
    }
  }, [hasActiveSession, activeGroup, activeProjectPath, l2Groups, activeDraft]);

  // The bare welcome screen (no session, no placeholder) starts where the user
  // last worked: the most recently used project with its default team. Applied
  // once per visit so later list refreshes never undo a choice the user made.
  const welcomeDefaultsAppliedRef = useRef(false);
  useEffect(() => {
    if (hasActiveSession || activeDraft || activeSessionId) {
      welcomeDefaultsAppliedRef.current = false;
      return;
    }
    if (welcomeDefaultsAppliedRef.current) return;
    if (groupsLoading || !sessionsLoaded || l2Groups.length === 0) return;
    welcomeDefaultsAppliedRef.current = true;
    const ctx = resolveNewChatContext("", sessions, l2Groups, projects);
    if (!ctx) return;
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setSelectedGroup(ctx.group);
    setSelectedProjectPath(ctx.projectPath);
  }, [hasActiveSession, activeDraft, activeSessionId, groupsLoading, sessionsLoaded, l2Groups, sessions, projects]);

  const selectedProject = projects.find((p) => pathsMatch(p.path, selectedProjectPath));

  const groupAgents = useMemo(() => {
    if (isL1Session) {
      let l1 = null;
      if (agentsData) {
        l1 = agentsData.agents.find((a) => a.id === "l1-agent");
      }
      const fallback: AgentInfo = {
        id: "main",
        instance_id: "",
        name: t('sidebar.assistant'),
        state: "stopped" as const,
        model_id: "Expert Model",
        provider_id: "",
        group: "",
        is_leader: true,
	        task_type: "",
        error_count: 0,
        last_error: "",
        pending_delegations: 0,
        mailbox_high: 0,
        mailbox_normal: 0,
      };
      return [l1 || fallback];
    }

    if (!activeGroup) return [];

    const team = teamsData?.teams.find(
      (t) => t.name.toLowerCase() === activeGroup.toLowerCase(),
    );
    if (!team) {
      return agentsData
        ? agentsData.agents.filter(
            (a) => a.group?.toLowerCase() === activeGroup.toLowerCase(),
          )
        : [];
    }

    return team.agents.map((tmpl) => {
      let live = undefined;
      if (tmpl.is_leader && activeSession?.agent_instance_id) {
        live = agentsData?.agents.find((a) => a.instance_id === activeSession.agent_instance_id);
      }

      
      const placeholder: AgentInfo = {
        id: tmpl.id,
        instance_id: "",
        name: tmpl.name,
        state: "stopped" as const,
        model_id: tmpl.model_id,
        provider_id: "",
        group: activeGroup,
        is_leader: tmpl.is_leader,
	        task_type: "",
        error_count: 0,
        last_error: "",
        pending_delegations: 0,
        mailbox_high: 0,
        mailbox_normal: 0,
      };
      return live || placeholder;
    });
  }, [agentsData, teamsData, activeGroup, isL1Session, activeSession, t]);

  const activeAgent = useMemo(() => {
    return groupAgents.find((a) => a.is_leader) || groupAgents[0] || null;
  }, [groupAgents]);

  const agentDisplayName = useMemo(() => {
    if (isL1Session) return t('sidebar.assistant');
    return activeSession?.agent_name || activeAgent?.name || t('sidebar.assistant');
  }, [isL1Session, activeSession, activeAgent, t]);

  const activeAgentInstanceId = isL1Session ? (groupAgents[0]?.instance_id || null) : (activeAgent?.instance_id || null);
  const finalMessages = currentMessages;
  // Bound how much of a long transcript renders at once; the newest messages
  // stay immediate and older ones mount during idle slices.
  const { visibleCount, includeAll } = useMessageWindow({
    total: finalMessages.length,
    sessionId: activeSessionId,
    scrollRef,
    keepPosition: showReturnToLatest,
  });
  const windowedMessages =
    visibleCount >= finalMessages.length
      ? finalMessages
      : finalMessages.slice(finalMessages.length - visibleCount);
  const messageSources = useMemo(() => sourceLayout(finalMessages), [finalMessages]);

  const activeRoute = activeSessionId ? routeSessions[activeSessionId] : undefined;
  const selectedRequestId = activeRoute?.requestId || Object.values(activeRequests ?? {}).find((request) => request.sessionId === activeSessionId)?.requestId;
  const runtimeRequests = activeSessionId
    ? Object.entries(runtimeStatus?.sessions ?? {})
      .filter(([key, runtime]) => runtimeSessionId(key, runtime) === activeSessionId)
      .map(([, runtime]) => runtime)
    : [];
  const requestRuntime = selectedRequestId
    ? runtimeRequests.find((runtime) => runtime.request_id === selectedRequestId)
    : undefined;
  const effectiveRequestRuntime = requestRuntime || runtimeRequests.find((runtime) => runtime.state !== "idle" && runtime.state !== "error") || runtimeRequests[0];
  const runtimeProcessing = runtimeRequests.some((runtime) => runtime.state !== "idle" && runtime.state !== "error");
  const runtimeDelegating = runtimeRequests.some((runtime) => runtime.delegating);
  const requestActive = (streaming || delegating || runtimeProcessing || runtimeDelegating) && !isSystemCommandRunning;
  const inputProviderName = requestActive ? (effectiveRequestRuntime?.provider_id || activeRoute?.providerId || "") : undefined;
  const inputModelName = requestActive ? (effectiveRequestRuntime?.model_id || activeRoute?.modelId || "") : undefined;
  const inputTaskLevel = requestActive ? (effectiveRequestRuntime?.task_type || activeRoute?.taskLevel || "") : undefined;
  const requestContextUsed = effectiveRequestRuntime?.ctxwin_used ?? sessionRuntime?.ctxwin_used ?? activeSession?.ctxwin_used ?? 0;
  const requestContextLimit = effectiveRequestRuntime?.ctxwin_limit ?? sessionRuntime?.ctxwin_limit ?? activeSession?.ctxwin_limit ?? 0;

  // Delegated agents: the dock above the composer, the inspector's Agents tab,
  // and a dialog where the session has no inspector.
  const delegations = useSessionDelegations(finalMessages);
  const turnDelegations = useMemo(() => delegations.filter((entry) => entry.currentTurn), [delegations]);
  const runningDelegations = delegations.filter((entry) => entry.status === "running").length;
  const offline = connectionStatus !== "connected";
  const now = useNow(runningDelegations > 0 && !offline);
  // Same condition the inspector itself renders under; elsewhere a dialog shows the agent.
  const inspectorAvailable = hasActiveSession && !designModeActive;
  const agentsTabShown = panelOpen && !designModeActive && inspectorTab === "agents";
  const [dialogAgentKey, setDialogAgentKey] = useState<string | null>(null);
  const [reveal, setReveal] = useState<DelegationReveal | null>(null);

  const showAgentsTab = useCallback((patch: Partial<Omit<InspectorSessionState, "lastActivity">>) => {
    useRuntimeStore.getState().setInspectorPanelWidth(panelWidth);
    updateInspectorSnapshot({ open: true, tab: "agents", ...patch });
  }, [panelWidth, updateInspectorSnapshot]);

  const openAgent = useCallback((key: string) => {
    if (inspectorAvailable) showAgentsTab({ selectedAgent: key });
    else setDialogAgentKey(key);
  }, [inspectorAvailable, showAgentsTab, setDialogAgentKey]);

  const openAgentsPanel = useCallback(() => {
    if (inspectorAvailable) {
      showAgentsTab({});
      return;
    }
    const first = sortDelegations(turnDelegations.length > 0 ? turnDelegations : delegations)[0];
    if (first) setDialogAgentKey(first.key);
  }, [inspectorAvailable, showAgentsTab, turnDelegations, delegations, setDialogAgentKey]);

  const locateAgent = useCallback((key: string) => {
    setDialogAgentKey(null);
    // The card may sit in a not-yet-mounted older message or a collapsed group.
    includeAll();
    detachFollow();
    setReveal({ key, nonce: Date.now() });
    let tries = 0;
    const attempt = () => {
      const card = scrollRef.current?.querySelector(`[data-delegation-key="${CSS.escape(key)}"]`);
      if (card) {
        card.scrollIntoView?.({ block: "center", behavior: "smooth" });
      } else if (++tries < 20) {
        setTimeout(attempt, 50);
      } else {
        toast.error(t("chat.agents.locateMissing"));
      }
    };
    requestAnimationFrame(attempt);
  }, [includeAll, detachFollow, t, setDialogAgentKey, setReveal]);

  const delegationFocus = useMemo(() => ({ open: openAgent, reveal }), [openAgent, reveal]);

  // A narrow inspector shows only the active tab's label; the others keep their icon and tooltip.
  const compactInspectorTabs = panelWidth < 420;
  const tabLabel = (tab: InspectorSessionState["tab"], label: string) => (
    <span className={cn(compactInspectorTabs && inspectorTab !== tab && "sr-only")}>{label}</span>
  );

  const handleSend = async (
    text: string,
    files?: { name: string; path: string }[],
    group?: string,
    projectPath?: string,
    selectedElement?: any,
  ): Promise<boolean> => {
    resetFollow();
    let targetSessionId = activeSessionId || undefined;
    // A placeholder new chat has no server session yet: treat it exactly like
    // "no session" so the message creates the real one below.
    const activeDraftId = isDraftSessionId(activeSessionId) ? activeSessionId : null;
    const hasServerSession = Boolean(activeSessionId) && activeDraftId === null;

    // Every L2 session needs an explicit team. Keep the composer draft when
    // a caller tries to submit before that context is available.
    if (!hasServerSession && !isL1Session && !group) return false;

    if (!isL1Session && group) {
      if (!hasServerSession) {
        // No session exists — auto-create one on first send. The composer may
        // carry a model chosen before the session existed; the store applies it
        // before the new session becomes active.
        const newId = await createL2Session(
          group,
          projectPath || "",
          activeDraft?.model ?? pendingModel,
          projectPath ? projects.find((p) => pathsMatch(p.path, projectPath))?.id : undefined,
        );
        if (newId) {
          targetSessionId = newId;
          navigate(`/chat/${newId}`);
        } else {
          toast.error(t('chat.sessionCreateFailed'));
          return false;
        }
      } else if (currentMessages.length === 0 && activeSession) {
        // Session exists but no messages — recreate if context changed
        const currentProjPath = activeSession.project_path || "";
        const currentGroup = activeSession.group || "";

        if (group !== currentGroup || !pathsMatch(projectPath || "", currentProjPath)) {
          const previousId = activeSessionId;
          // The replacement session must inherit the model the user already
          // chose; recreating it as "auto" silently resets the composer.
          const carriedModel = previousId
            ? useChatStore.getState().sessionModels[previousId]?.selection ?? null
            : null;
          const newId = await createL2Session(group, projectPath || "", carriedModel);
          if (newId) {
            if (previousId && previousId !== newId) {
              await deleteL2Session(previousId);
            }
            targetSessionId = newId;
            navigate(`/chat/${newId}`);
          } else {
            toast.error(t('chat.sessionCreateFailed'));
            return false;
          }
        }
      }
    }

    const { activeDesignFile, hasDrawings } = designModeActive
      ? designContextRef.current
      : { activeDesignFile: undefined, hasDrawings: false };

    const accepted = await send(
      text,
      files,
      targetSessionId,
      designModeActive ? selectedElement : undefined,
      activeDesignFile,
      hasDrawings,
    );
    if (accepted !== false) {
      setDesignSelectedTarget(null);
      // Activity drives the session list order: move this session to the top
      // right away instead of waiting for the next list refetch.
      if (targetSessionId) touchSession(targetSessionId);
    }
    return accepted !== false;
  };


  const handleUserInteraction = useCallback(() => {
    detachFollow();
  }, [detachFollow]);

  // Reset scroll state on session change
  useEffect(() => {
    resetFollow();
    followOutput();
  }, [activeSessionId, followOutput, resetFollow]);


  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    let cooldownTimer: ReturnType<typeof setTimeout> | null = null;
    const handleScroll = () => {
      const { scrollTop, scrollHeight } = el;

      const hasMore = transcript.hasMore;
      const isLoading = transcript.loadingOlder;

      if (
        scrollTop < 50 &&
        hasMore &&
        !isLoading &&
        !loadingMore.current &&
        cooldownTimer === null
      ) {
        loadingMore.current = true;
        const prevHeight = scrollHeight;
        transcript.loadOlder().then(() => {
          // An explicit request for history shows the page that just arrived.
          includeAll();
          if (scrollRef.current) {
            const diff = scrollRef.current.scrollHeight - prevHeight;
            scrollRef.current.scrollTop = diff;
          }
          loadingMore.current = false;
          cooldownTimer = setTimeout(() => {
            cooldownTimer = null;
          }, 200);
        });
      }
    };
    el.addEventListener("scroll", handleScroll);
    return () => {
      el.removeEventListener("scroll", handleScroll);
      if (cooldownTimer !== null) clearTimeout(cooldownTimer);
    };
  }, [transcript, includeAll]);

  useLayoutEffect(() => {
    if (windowedMessages.length === 0) return;
    followOutput();
  }, [windowedMessages, followOutput]);

  const matchedRegAgent = useMemo(() => {
    if (!activeAgent || !registeredAgents) return null;
    return registeredAgents.find(
      (ra) => ra.id.toLowerCase() === activeAgent.id.toLowerCase()
    );
  }, [activeAgent, registeredAgents]);

  const refreshSkills = useCallback(() => {
    getSkills()
      .then((resp) => setSkills(resp.skills || []))
      .catch(() => {});
  }, []);

  const filteredSkillNames = useMemo(() => {
    if (isL1Session || !activeSessionId) {
      // L1 session (Chief Secretary) or Welcome/Empty Screen (before selecting an L2 agent session)
      return skills.map((s) => s.name);
    }
    if (matchedRegAgent) {
      const allowedIds = new Set(
        matchedRegAgent.skill_ids ?? [],
      );
      return skills
        .filter((s) => allowedIds.has(s.id))
        .map((s) => s.name);
    }
    return [];
  }, [isL1Session, activeSessionId, matchedRegAgent, skills]);

  const sharedInputProps = {
    onSend: handleSend,
    onCancel: cancel,
    streaming,
    delegating,
    disabled: delegating || connectionStatus !== "connected",
    groups: l2Groups,
    groupsLoading,
    groupsError,
    onRetryGroups: () => setGroupsReloadKey((value) => value + 1),
    projects,
    selectedGroup,
    selectedProjectPath,
    onGroupChange: setSelectedGroup,
    onProjectChange: setSelectedProjectPath,
    skillNames: filteredSkillNames,
    onRefreshSkills: refreshSkills,
    selectedTarget: designSelectedTarget,
    onClearSelectedTarget: () => setDesignSelectedTarget(null),
  };

  if (!activeSessionId && !designModeActive) {
    return (
      <div className="flex-1 flex flex-col items-center justify-center p-8 overflow-y-auto bg-background select-none h-full w-full">
        <div
          className="w-full flex flex-col items-center space-y-8"
          style={{ maxWidth: messageMaxWidth }}
        >
          <div className="text-center space-y-3">
            <div className="h-16 w-16 rounded-2xl bg-primary/10 border border-primary/20 flex items-center justify-center text-primary mx-auto mb-2 shadow-inner">
              <Bot className="h-8 w-8 animate-pulse" />
            </div>
            <h1 className="text-3xl font-extrabold tracking-tight text-foreground bg-gradient-to-r from-foreground to-foreground/75 bg-clip-text">
              {t('chat.welcomeTitle')}
            </h1>
            <p className="text-sm text-muted-foreground max-w-md mx-auto text-center">
              {t('chat.welcomeDesc')}
            </p>
          </div>

          {/* ChatInput with selectors — available immediately for composing first message */}
          <div className="w-full px-8">
            <ChatInput
              {...sharedInputProps}
              activeSessionId={undefined}
              showL2Selectors={true}
              ctxwinUsed={0}
              ctxwinLimit={0}
              teamHarness={teamHarness}
              atRootDir={selectedProjectPath || ""}
              processing={false}
            />
          </div>
        </div>
      </div>
    );
  }

  return (
    <div
      className="flex h-full w-full overflow-hidden bg-background"
      data-workspace={workspaceCapabilities.workspace}
      data-design-layout={designModeActive ? workspaceCapabilities.designLayout : undefined}
    >
      {/* Pane 3: Chat conversation bubble stream */}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden h-full bg-background relative">
        {/* Chat header — split into chat section + panel section when inspector is open */}
        <header
          className={cn(
            "flex h-12 items-center border-b border-border/30 select-none bg-card/20 shrink-0"
          )}
        >
          {/* Left section: chat header area — fills remaining space */}
          <div
            className={cn(
              "flex items-center gap-3 h-full pr-6",
              sidebarCollapsed ? "pl-[115px]" : "pl-6",
              showInspector
                ? "flex-1 justify-between"
                : "flex-1 justify-between",
              isResizing ? "transition-none" : "transition-all duration-300",
              designModeActive && "min-w-[320px]"
            )}
          >
            <div className="flex items-center gap-2 min-w-0">
              <h1
                key={activeSession?.name ?? (activeGroup ?? "loading")}
                className="text-xs font-bold text-foreground truncate font-mono animate-in fade-in duration-200"
              >
                {activeSession?.name ||
                  (isL1Session
                    ? t('chat.general')
                    : activeGroup
                      ? `${activeGroup} Team`
                      : "Loading…")}
              </h1>
              {connectionStatus === "reconnecting" && (
                <span
                  className="flex items-center gap-1 text-[10px] text-amber-500 font-medium animate-pulse shrink-0"
                  role="status"
                >
                  <span className="h-1.5 w-1.5 rounded-full bg-amber-500 animate-ping absolute inline-flex h-1.5 w-1.5 rounded-full opacity-75" />
                  <span className="relative inline-flex rounded-full h-1.5 w-1.5 bg-amber-500" />
                  Reconnecting…
                </span>
              )}
              {connectionStatus === "disconnected" && (
                <button
                  type="button"
                  onClick={() => wsManager.connect()}
            className="flex items-center gap-1 text-[10px] text-destructive font-medium shrink-0 cursor-pointer rounded px-1.5 py-0.5 -mx-1.5 hover:bg-destructive/10 transition-colors"
                  title="Click to retry the connection"
                >
                  <span className="h-1.5 w-1.5 rounded-full bg-destructive animate-pulse" />
                  Disconnected — retry
                </button>
              )}
            </div>
            <div className="flex items-center gap-2">
              {delegations.length > 0 && !agentsTabShown && (
                <button
                  type="button"
                  onClick={openAgentsPanel}
                  className="relative flex items-center gap-1 p-1.5 rounded-md hover:bg-foreground/5 transition-all cursor-pointer text-muted-foreground"
                  title={t("chat.agents.open")}
                  aria-label={t("chat.agents.open")}
                  data-testid="agents-header-button"
                >
                  <Users className="h-4 w-4" />
                  {runningDelegations > 0 && (
                    <span className="min-w-4 rounded-full bg-signal/15 px-1 text-[10px] font-medium tabular-nums text-signal">
                      {runningDelegations}
                    </span>
                  )}
                </button>
              )}
              {!showInspector && !designModeActive && (
                <button
                  onClick={() => toggleInspector(true)}
                  className="p-1.5 rounded-md hover:bg-foreground/5 transition-all cursor-pointer text-muted-foreground"
                  title="Show Task Status Panel"
                >
                  <PanelRight className="h-4 w-4" />
                </button>
              )}
            </div>
          </div>

          {/* Right section: panel header area — aligned to inspector width */}
          <div
            className={cn(
              "shrink-0 flex items-center justify-between h-full border-l border-border/30 bg-card/20 px-3 overflow-hidden",
              isResizing ? "transition-none" : "transition-[width,opacity,border-color] duration-300 ease-out",
              panelOpen ? "opacity-100 border-border/30" : "opacity-0 border-transparent pointer-events-none",
            )}
            style={{ width: isSinglePaneDesign ? undefined : panelOpen ? (designModeActive ? panelWidth + 4 : panelWidth) : 0 }}
          >
            {designModeActive ? (
              <div className="flex items-center justify-between w-full">
                <div className="flex items-center gap-2">
                  <Palette className="h-4 w-4 text-signal animate-pulse" />
                  <span className="text-xs font-bold text-foreground font-mono">DESIGN PREVIEW</span>
                </div>
              </div>
            ) : (
              <>
                <div className="flex items-center gap-1">
                  <button
                    onClick={() => updateInspectorSnapshot({ tab: "files" })}
                      title={"Files"}
                    className={cn(
                      "flex shrink-0 items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors cursor-pointer",
                      inspectorTab === "files"
                        ? "bg-primary/10 text-primary"
                        : "text-muted-foreground hover:text-foreground hover:bg-foreground/5",
                    )}
                  >
                    <FolderOpen className="h-3.5 w-3.5" />
                    {tabLabel("files", "Files")}
                  </button>
                  <button
                    onClick={() => updateInspectorSnapshot({ tab: "changes" })}
                      title={"Changes"}
                    className={cn(
                      "flex shrink-0 items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors cursor-pointer",
                      inspectorTab === "changes"
                        ? "bg-primary/10 text-primary"
                        : "text-muted-foreground hover:text-foreground hover:bg-foreground/5",
                    )}
                  >
                    <Layers className="h-3.5 w-3.5" />
                    {tabLabel("changes", "Changes")}
                  </button>
                  <button
                    onClick={() => updateInspectorSnapshot({ tab: "previews" })}
                      title={t("preview.tab")}
                    className={cn(
                      "flex shrink-0 items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors cursor-pointer",
                      inspectorTab === "previews"
                        ? "bg-primary/10 text-primary"
                        : "text-muted-foreground hover:text-foreground hover:bg-foreground/5",
                    )}
                  >
                    <Globe className="h-3.5 w-3.5" />
                    {tabLabel("previews", t("preview.tab"))}
                  </button>
                  {activeSession?.plans && activeSession.plans.length > 0 && (
                    <button
                      onClick={() => updateInspectorSnapshot({ tab: "plan" })}
                      title={"Plan"}
                      className={cn(
                        "flex shrink-0 items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors cursor-pointer",
                        inspectorTab === "plan"
                          ? "bg-primary/10 text-primary"
                          : "text-muted-foreground hover:text-foreground hover:bg-foreground/5",
                      )}
                    >
                      <FileText className="h-3.5 w-3.5" />
                      {tabLabel("plan", "Plan")}
                    </button>
                  )}
                  {(delegations.length > 0 || inspectorTab === "agents") && (
                    <button
                      onClick={() => updateInspectorSnapshot({ tab: "agents" })}
                      title={t("chat.agents.tab")}
                      className={cn(
                        "flex shrink-0 items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors cursor-pointer",
                        inspectorTab === "agents"
                          ? "bg-primary/10 text-primary"
                          : "text-muted-foreground hover:text-foreground hover:bg-foreground/5",
                      )}
                    >
                      <Users className="h-3.5 w-3.5" />
                      {tabLabel("agents", t("chat.agents.tab"))}
                      {runningDelegations > 0 && (
                        <span className="min-w-4 rounded-full bg-signal/15 px-1 text-[10px] tabular-nums text-signal">
                          {runningDelegations}
                        </span>
                      )}
                    </button>
                  )}
                </div>
                <button
                  onClick={() => toggleInspector(false)}
                  className="shrink-0 p-1.5 rounded-md text-muted-foreground hover:text-foreground hover:bg-foreground/5 transition-colors cursor-pointer"
                  title="Close Panel"
                >
                  <PanelRight className="h-3.5 w-3.5" />
                </button>
              </>
            )}
          </div>
        </header>
        <ErrandStatusBar sessionId={activeSessionId ?? undefined} />

        {/* Outer container for chat content + inspector split layout */}
        <div
          ref={splitContainerRef}
          className={cn(
            "flex flex-1 min-h-0 overflow-hidden relative",
            isSinglePaneDesign ? "flex-col" : "flex-row",
            isResizing && "select-none",
          )}
          data-design-layout={designModeActive ? workspaceCapabilities.designLayout : undefined}
        >
          {/* Conversation stream */}
          <div className={cn(
            "chat-layout h-full bg-background relative",
            isResizing ? "transition-none" : "transition-all duration-300",
            designModeActive ? "flex-1 min-w-[320px]" : "flex-1 min-w-0"
          )}>
            {finalMessages.length === 0 ? (
              <div className="row-span-2 min-h-0 flex flex-col items-center justify-center p-6 overflow-y-auto bg-background">
                  <div
                    className={`w-full flex flex-col items-center space-y-8 ${designModeActive ? 'px-2' : 'px-4'} select-none`}
                    style={{ maxWidth: messageMaxWidth }}
                  >
                  {/* Centered Heading */}
                  {!activeSessionId ? (
                    <div className="text-center space-y-3">
                      <div className="h-16 w-16 rounded-2xl bg-primary/10 border border-primary/20 flex items-center justify-center text-primary mx-auto mb-2 shadow-inner">
                        <Bot className="h-8 w-8 animate-pulse" />
                      </div>
                      <h1 className="text-3xl font-extrabold tracking-tight text-foreground bg-gradient-to-r from-foreground to-foreground/75 bg-clip-text">
                        {t('chat.welcomeTitle')}
                      </h1>
                      <p className="text-sm text-muted-foreground max-w-md mx-auto text-center font-normal">
                        {t('chat.welcomeDesc')}
                      </p>
                    </div>
                  ) : (
                    <h1 className="text-3xl font-semibold text-foreground tracking-tight text-center">
                      {isL1Session
                        ? t('chat.welcomeL1')
                        : t('chat.welcomeL2', { project: selectedProject?.name || t('chat.local') })}
                    </h1>
                  )}

                  {/* Redesigned Input Card */}
                  <div className="w-full px-4">
                    <ChatInput
                      {...sharedInputProps}
                      activeSessionId={activeSessionId || undefined}
                      showL2Selectors={!isL1Session}
                      ctxwinUsed={requestContextUsed}
                      ctxwinLimit={requestContextLimit}
                      teamHarness={teamHarness}
                      sessionUsage={activeSession?.usage}
                      atRootDir={activeSession?.project_path || ""}
                      processing={requestActive}
                      modelName={inputModelName}
                      taskLevel={inputTaskLevel}
                    />
                  </div>
                </div>
              </div>
            ) : (
              <>
                <div
                  ref={scrollRef}
                  data-chat-viewport
                  className="chat-output p-6"
                >
                  <div
                    ref={contentRef}
                    className={`mx-auto w-full space-y-6 ${designModeActive ? 'px-2' : 'px-4'}`}
                    style={{ maxWidth: messageMaxWidth }}
                  >
                    {activeSessionId && (transcript.loadingOlder || transcript.status === "loading") && (
                      <div className="flex items-center justify-center py-4">
                        <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
                        <span className="text-xs text-muted-foreground font-mono ml-2">
                          Loading history...
                        </span>
                      </div>
                    )}

                    <DelegationFocusContext.Provider value={delegationFocus}>
                    {windowedMessages.map((msg, index) => (
                      <ChatMessageView
                        key={msg.id}
                        message={msg}
                        showWebLabel={messageSources.showWebLabel}
                        collapseHeader={index > 0 && messageSources.collapsed.has(msg.id)}
                        agentName={agentDisplayName}
                        isStreaming={streaming}
                        onUserInteraction={handleUserInteraction}
                        modelName={inputModelName}
                        sessionId={activeSessionId ?? undefined}
                        sessionAgentId={activeAgentInstanceId}
                      />
                    ))}

                    </DelegationFocusContext.Provider>

                    <CompactionStatusRows
                      rows={compactions}
                      committedRequestIds={compactionEventRequests(finalMessages)}
                    />

                    {delegating && turnDelegations.length === 0 && (
                      <div className="flex items-center gap-2.5 text-xs text-muted-foreground bg-secondary/30 p-3 rounded-lg border border-border/25 font-mono animate-pulse">
                        <Activity className="h-3.5 w-3.5 text-signal animate-spin" />
                        <span>
                          Team is collaborating and delegating, please wait...
                        </span>
                      </div>
                    )}

                    {/* Bottom-of-stream working indicator — shows a soft
                        breathing light while the
                        agent is actively processing. Mounted at the very
                        end of the stream so it tracks the latest message
                        and stays anchored when auto-scrolling. */}
                    {requestActive && (
                      <AgentWorkingIndicator
                        agentName={agentDisplayName}
                        providerName={inputProviderName}
                        modelName={inputModelName}
                        taskLevel={inputTaskLevel}
                        delegating={delegating || runtimeDelegating}
                        hideModelInfo
                        compact={designModeActive}
                      />
                    )}

                    <div className="h-2" />
                  </div>
                  {showReturnToLatest && <button type="button" onClick={jumpToLatest} className="sticky bottom-3 z-10 mx-auto block rounded-full border border-border bg-card px-4 py-2 text-xs font-medium text-foreground shadow-md hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring">{t("chat.returnToLatest")}</button>}
                </div>



                <div className="chat-composer px-6" data-chat-composer>
                  <div className="mx-auto w-full px-8" style={{ maxWidth: messageMaxWidth }}>
                    <AgentDock
                      entries={turnDelegations}
                      selectedKey={agentsTabShown ? inspectorSnapshot.selectedAgent : dialogAgentKey ?? undefined}
                      onOpen={openAgent}
                      onOpenAll={openAgentsPanel}
                      onLocate={locateAgent}
                      now={now}
                      offline={offline}
                    />
                    {retiredTeam ? (
                      <div
                        role="status"
                        data-testid="retired-team-notice"
                        className="mb-4 rounded-xl border border-border/50 bg-muted/30 px-4 py-3 text-xs text-muted-foreground"
                      >
                        {t('chat.retiredTeamNotice', { team: activeSession?.group ?? '' })}
                      </div>
                    ) : (
                    <ChatInput
                      {...sharedInputProps}
                      activeSessionId={activeSessionId || undefined}
                      showL2Selectors={!isL1Session}
                      readOnlySelectors={true}
                      ctxwinUsed={requestContextUsed}
                      ctxwinLimit={requestContextLimit}
                      teamHarness={teamHarness}
                      sessionUsage={activeSession?.usage}
                      atRootDir={activeSession?.project_path || ""}
                      processing={requestActive}
                      modelName={inputModelName}
                      taskLevel={inputTaskLevel}
                    />
                    )}
                  </div>
                </div>
              </>
            )}
          </div>

          {/* Right Inspector panel or Design Preview */}
          {/* Resize handle */}
          {!designModeActive && panelOpen && (
            <div
              onMouseDown={handleResizeStart}
              className={cn(
                "w-1 shrink-0 cursor-col-resize hover:bg-primary/40 active:bg-primary/40 transition-colors",
                isResizing && "bg-primary/40",
              )}
            />
          )}
          <div
            className={cn(
              "h-full overflow-hidden bg-card/5 flex flex-col shrink-0 relative",
              isSinglePaneDesign ? "w-full flex-1 min-h-0 border-t" : "border-l",
              isResizing ? "transition-none" : "transition-[width,opacity,border-color] duration-300 ease-out",
              panelOpen ? "opacity-100" : "opacity-0 border-transparent pointer-events-none",
            )}
            style={{ width: isSinglePaneDesign ? undefined : panelOpen ? (designModeActive ? panelWidth + 4 : panelWidth) : 0 }}
          >
            {designModeActive && !isSinglePaneDesign && (
              <div
                onMouseDown={handleResizeStart}
                className={cn(
                  "absolute left-0 top-0 w-1 h-full cursor-col-resize hover:bg-primary/40 active:bg-primary/40 transition-colors z-50",
                  isResizing && "bg-primary/40",
                )}
              />
            )}
            {/* Panel content */}
            <div className="flex-1 min-h-0 overflow-hidden">
              {(panelOpen || panelContentAlive) && (designModeActive ? (
                <ChatDesignPanel
                  isDesignMode={designModeActive}
                  onDesignModeToggle={(enabled) => setDesignMode(enabled)}
                  panelWidth={panelWidth}
                  onResizeStart={isSinglePaneDesign ? undefined : handleResizeStart}
                  isResizing={isResizing}
                  selectedProjectPath={selectedProjectPath}
                  selectedGroup={selectedGroup}
                  onSelectedTargetChange={setDesignSelectedTarget}
                  onDesignContextChange={(ctx) => { designContextRef.current = ctx; }}
                />
              ) : (
                <SessionInspectorPanel
                  activeSession={activeSession}
                  inspectorTab={inspectorTab}
                  panelWidth={panelWidth}
                  projectPathFallback={selectedProjectPath || undefined}
                  selectedPlan={inspectorSnapshot.selectedPlan}
                  onSelectedPlanChange={(path) => updateInspectorSnapshot({ selectedPlan: path })}
                  agentsPanel={activeSessionId ? (
                    <AgentsInspector
                      sessionId={activeSessionId}
                      entries={delegations}
                      selectedKey={inspectorSnapshot.selectedAgent}
                      onSelect={(key) => updateInspectorSnapshot({ selectedAgent: key })}
                      onLocate={locateAgent}
                      now={now}
                    />
                  ) : null}
                />
              ))}
            </div>
          </div>
        </div>
      </div>
      <AgentsDialog
        sessionId={activeSessionId}
        entries={delegations}
        selectedKey={dialogAgentKey}
        onSelect={setDialogAgentKey}
        onClose={() => setDialogAgentKey(null)}
        onLocate={locateAgent}
        now={now}
      />
    </div>
  );
}
