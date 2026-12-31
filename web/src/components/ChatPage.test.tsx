import userEvent from "@testing-library/user-event";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessage } from "@/types";
import { ChatPage } from "./ChatPage";
import { useInspectorStateStore } from "@/stores/inspectorStateStore";

const mocks = vi.hoisted(() => ({
  loadHistory: vi.fn(),
  loadMoreHistory: vi.fn().mockResolvedValue(undefined),
  setActiveSession: vi.fn(),
  createL2Session: vi.fn(),
  deleteL2Session: vi.fn(),
  fetchLiveAgents: vi.fn(),
  fetchTeams: vi.fn(),
  chatStreamSend: vi.fn().mockResolvedValue(undefined),
  getSkills: vi.fn().mockResolvedValue({ skills: [], total: 0 }),
  listAgents: vi.fn().mockResolvedValue([]),
  chatInputProps: {} as {
    skillNames?: string[];
    onRefreshSkills?: () => void;
    onSend?: (
      text: string,
      files?: { name: string; path: string }[],
      group?: string,
      projectPath?: string,
      selectedElement?: unknown,
    ) => Promise<void>;
    modelName?: string;
    processing?: boolean;
  },
  setInspectorPanelWidth: vi.fn(),
  resizablePaneArgs: {} as {
    inspectorWidth?: number;
    onInspectorWidthChange?: (width: number) => void;
  },
  runtimeStoreState: {
    connectionStatus: "connected",
    sidebarCollapsed: false,
    isDesignMode: false,
    status: null,
    setInspectorPanelWidth: vi.fn(),
    setDesignMode: vi.fn(),
  },
  designPanelProps: {} as {
    onResizeStart?: unknown;
    onDesignContextChange?: (ctx: { activeDesignFile?: string; hasDrawings: boolean }) => void;
  },
  inspectorPanelProps: {} as {
    inspectorTab?: 'files' | 'changes' | 'plan';
    selectedPlan?: string;
    onSelectedPlanChange?: (path: string) => void;
  },
}));

let routeSessionId = "channel-l2";

const chatStoreState = {
  activeSessionId: "channel-l2",
  messages: { "channel-l2": [] as ChatMessage[] },
  streamingSessions: {},
  systemCommandSessions: {},
  delegatingSessions: {},
  routeSessions: {},
  sessions: [
    {
      id: "channel-l2",
      group: "team",
      agent_instance_id: "l2-instance",
      agent_name: "Channel L2",
      project_path: "",
    },
  ],
  drafts: [] as Array<Record<string, unknown>>,
  pendingModel: null as Record<string, unknown> | null,
  sessionsLoading: false,
  sessionsLoaded: true,
  historyHasMore: {},
  historyLoading: {},
  loadHistory: mocks.loadHistory,
  loadMoreHistory: mocks.loadMoreHistory,
  setActiveSession: mocks.setActiveSession,
  createL2Session: mocks.createL2Session,
  deleteL2Session: mocks.deleteL2Session,
  touchSession: vi.fn(),
};

vi.mock("react-router-dom", () => ({
  useParams: () => ({ sessionId: routeSessionId }),
  useNavigate: () => vi.fn(),
}));

vi.mock("@/stores/chatStore", () => ({
  useChatStore: (selector: (state: typeof chatStoreState) => unknown) =>
    selector(chatStoreState),
  isDraftSessionId: (id?: string | null) => !!id && id.startsWith("draft:"),
}));

vi.mock("@/stores/agentStore", () => ({
  useAgentStore: (selector: (state: unknown) => unknown) =>
    selector({
      agents: {
        agents: [
          {
            id: "leader",
            instance_id: "l2-instance",
            state: "processing",
            group: "team",
            is_leader: true,
          },
        ],
      },
      teams: { teams: [{ name: "team", agents: [{ id: "leader", is_leader: true }] }] },
      fetchLiveAgents: mocks.fetchLiveAgents,
      fetchTeams: mocks.fetchTeams,
    }),
}));

vi.mock("@/stores/runtimeStore", () => ({
  useRuntimeStore: Object.assign(
    (selector: (state: typeof mocks.runtimeStoreState) => unknown) =>
      selector(mocks.runtimeStoreState),
    { getState: () => mocks.runtimeStoreState },
  ),
}));

vi.mock("@/stores/connectionStore", () => ({
  useConnectionStore: (selector: (state: { backendStatus: { running: boolean } }) => unknown) =>
    selector({ backendStatus: { running: true } }),
}));

vi.mock("@/hooks/useChatStream", () => ({
  useChatStream: () => ({ send: mocks.chatStreamSend, cancel: vi.fn() }),
}));

vi.mock("@/hooks/useTranscript", () => ({
  useTranscript: (sessionId: string | null) => ({
    messages: (sessionId && chatStoreState.messages[sessionId as "channel-l2"]) || [],
    status: "live",
    hasMore: false,
    loadingOlder: false,
    loadOlder: mocks.loadMoreHistory,
  }),
}));

vi.mock("@/hooks/useAgentStream", () => ({
  useAgentStream: () => ({
    agent_id: "l2-instance",
    processing: true,
    segments: [{ type: "content", text: "channel L2 live output" }],
    iteration: 1,
  }),
}));

vi.mock("@/hooks/useResizablePanes", () => ({
  useResizablePanes: (
    _isDesignMode: boolean,
    _activeSessionId: string | null,
    inspectorWidth?: number,
    onInspectorWidthChange?: (width: number) => void,
  ) => {
    mocks.resizablePaneArgs = { inspectorWidth, onInspectorWidthChange };
    return {
      panelWidth: inspectorWidth ?? 0,
      isResizing: false,
      splitContainerRef: { current: null },
      handleResizeStart: vi.fn(),
      containerWidth: 1024,
    };
  },
}));

vi.mock("@/hooks/useStickToBottom", () => ({
  useStickToBottom: () => ({
    contentRef: { current: null },
    followOutput: vi.fn(),
    resetFollow: vi.fn(),
    detachFollow: vi.fn(),
    syncFollowState: vi.fn(),
  }),
}));

vi.mock("@/lib/api", () => ({
  listL2Groups: vi.fn().mockResolvedValue(["team"]),
  listProjects: vi.fn().mockResolvedValue([]),
  getTeams: vi.fn().mockResolvedValue({ teams: [] }),
  getSkills: mocks.getSkills,
  listAgents: mocks.listAgents,
}));

vi.mock("@/lib/i18n", () => ({
  useTranslation: vi.fn().mockReturnValue({ t: (key: string) => key }),
}));

vi.mock("@/lib/websocket", () => ({
  wsManager: { hasChatHandler: () => false },
}));

vi.mock("@/components/ChatMessage", () => ({
  ChatMessageView: ({ message }: { message: { segments: Array<{ text?: string }> } }) => (
    <div>{message.segments.map((segment) => segment.text).join("")}</div>
  ),
}));

vi.mock("@/components/ChatInput", () => ({
  ChatInput: (props: typeof mocks.chatInputProps) => {
    mocks.chatInputProps = props;
    return <div data-testid="chat-input" />;
  },
}));
vi.mock("./chat/SessionInspectorPanel", () => ({
  SessionInspectorPanel: (props: typeof mocks.inspectorPanelProps) => {
    mocks.inspectorPanelProps = props;
    return (
      <div data-testid="inspector-panel" data-tab={props.inspectorTab} data-plan={props.selectedPlan}>
        <button onClick={() => props.onSelectedPlanChange?.('/plans/a.md')}>select plan a</button>
      </div>
    );
  },
}));
vi.mock("@/components/ChatDesignPanel", () => ({
  ChatDesignPanel: (props: {
    isDesignMode: boolean;
    onResizeStart?: unknown;
    onDesignContextChange?: (ctx: { activeDesignFile?: string; hasDrawings: boolean }) => void;
  }) => {
    mocks.designPanelProps = props;
    return <div data-testid="design-panel" data-design-mode={String(props.isDesignMode)} />;
  },
}));

function setViewport(width: number, height: number) {
  Object.defineProperty(window, "innerWidth", { configurable: true, value: width });
  Object.defineProperty(window, "innerHeight", { configurable: true, value: height });
  window.dispatchEvent(new Event("resize"));
}

beforeEach(() => {
  localStorage.clear();
  useInspectorStateStore.setState({ sessions: {} });
  routeSessionId = "channel-l2";
  mocks.runtimeStoreState.isDesignMode = false;
  mocks.runtimeStoreState.setDesignMode = vi.fn((enabled: boolean) => {
    mocks.runtimeStoreState.isDesignMode = enabled;
  });
  mocks.chatStreamSend.mockClear();
  mocks.chatInputProps = {};
  chatStoreState.drafts = [];
  mocks.designPanelProps = {};
  mocks.inspectorPanelProps = {};
  mocks.resizablePaneArgs = {};
  chatStoreState.activeSessionId = "channel-l2";
  chatStoreState.pendingModel = null;
  chatStoreState.sessionsLoading = false;
  chatStoreState.sessionsLoaded = true;
  chatStoreState.sessions = [
    {
      id: "channel-l2",
      group: "team",
      agent_instance_id: "l2-instance",
      agent_name: "Channel L2",
      project_path: "",
      plans: ['/plans/a.md', '/plans/b.md'],
    },
    {
      id: "channel-other",
      group: "team",
      agent_instance_id: "l2-other",
      agent_name: "Channel Other",
      project_path: "",
      plans: ['/plans/other.md'],
    },
  ];
  chatStoreState.messages["channel-l2"] = [];
  chatStoreState.streamingSessions = {};
  chatStoreState.routeSessions = {};
  setViewport(1024, 768);
});

vi.mock("./chat/DelegationStreamPane", () => ({
  DelegationStreamPane: ({ callId }: { callId: string }) => <div data-testid="detail">{callId}</div>,
}));

function delegatedMessage(id: string, finishedAt = new Date().toISOString()): ChatMessage {
  return {
    id, role: "assistant", timestamp: "",
    segments: [{ type: "tool_call", callId: id, name: "delegate_" + id, args: "{}", done: true, finishedAt }],
  };
}

describe("ChatPage", () => {
  it.each([false, true])("refreshes team slash skills without a live agent (draft: %s)", async (draft) => {
    if (draft) {
      chatStoreState.sessions = [];
      chatStoreState.drafts = [{ id: "channel-l2", group: "team" }];
    }
    const leader = { id: "lead", team_name: "team", is_leader: true };
    const catalog = { skills: [{ id: "a", name: "alpha" }, { id: "b", name: "beta" }] };
    mocks.getSkills.mockResolvedValueOnce(catalog).mockResolvedValueOnce(catalog);
    mocks.listAgents.mockResolvedValueOnce([{ ...leader, skill_ids: ["a"] }])
      .mockResolvedValueOnce([{ ...leader, skill_ids: ["b"] }]);
    render(<ChatPage />);
    await waitFor(() => expect(mocks.chatInputProps.skillNames).toEqual(["alpha"]));
    await act(async () => { mocks.chatInputProps.onRefreshSkills?.(); });
    expect(mocks.chatInputProps.skillNames).toEqual(["beta"]);
  });

  it("returns focus to the dock when dismissing a detail opened through the list", async () => {
    const user = userEvent.setup();
    chatStoreState.messages["channel-l2"] = [{ ...delegatedMessage("first"), segments: [...delegatedMessage("first").segments, ...delegatedMessage("second").segments] }];
    render(<ChatPage />);
    const dock = screen.getByTestId("agent-dock");
    await user.click(dock);
    await user.click(await screen.findByText("first"));
    expect(screen.getByTestId("detail")).toHaveTextContent("first");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByTestId("detail")).toBeNull());
    await waitFor(() => expect(dock).toHaveFocus());
  });

  it("isolates turn details from history and restores the mounted workspace after side reading", async () => {
    chatStoreState.messages["channel-l2"] = [
      delegatedMessage("earlier", "2025-01-01T00:00:00Z"),
      { id: "turn", role: "user", timestamp: "", segments: [] },
      delegatedMessage("current"),
    ];
    useInspectorStateStore.getState().updateSession("channel-l2", { open: true, tab: "files" });
    render(<ChatPage />);
    const panel = screen.getByTestId("inspector-panel");
    expect(screen.queryByTitle("chat.agents.tab")).toBeNull();
    fireEvent.click(screen.getByTestId("agents-header-button"));
    fireEvent.click(await screen.findByText("earlier"));
    expect(screen.getByTestId("detail")).toHaveTextContent("earlier");
    fireEvent.click(screen.getByText("common.closeDialog"));
    fireEvent.click(screen.getByTestId("agent-dock"));
    expect(screen.getByTestId("detail")).toHaveTextContent("current");
    expect(panel).toBeVisible();
    fireEvent.click(screen.getByText("chat.agents.side"));
    expect(panel).not.toBeVisible();
    act(() => mocks.resizablePaneArgs.onInspectorWidthChange?.(512));
    expect(mocks.resizablePaneArgs.inspectorWidth).toBe(512);
    expect(screen.getByTestId("detail")).toHaveTextContent("current");
    fireEvent.click(screen.getByLabelText("chat.agents.closeSide"));
    expect(mocks.resizablePaneArgs.inspectorWidth).toBe(300);
    expect(screen.getByTestId("inspector-panel")).toBe(panel);
    expect(panel).toBeVisible();
    expect(panel).toHaveAttribute("data-tab", "files");
  });

  it("does not persist temporary side reading or transfer it across chats", () => {
    chatStoreState.messages["channel-l2"] = [delegatedMessage("current")];
    const view = render(<ChatPage />);
    fireEvent.click(screen.getByTestId("agent-dock"));
    expect(screen.queryByTestId("inspector-panel")).toBeNull();
    fireEvent.click(screen.getByText("chat.agents.side"));
    expect(screen.getByTestId("detail")).toHaveTextContent("current");
    expect(useInspectorStateStore.getState().sessions["channel-l2"]?.open).toBeFalsy();
    routeSessionId = chatStoreState.activeSessionId = "channel-other";
    view.rerender(<ChatPage />);
    routeSessionId = chatStoreState.activeSessionId = "channel-l2";
    view.rerender(<ChatPage />);
    expect(screen.queryByTestId("detail")).toBeNull();
  });

  it("restores inspector open, tab, and selected Plan snapshots per session", async () => {
    let view = render(<ChatPage />);

    fireEvent.click(screen.getByTitle('Show Task Status Panel'));
    fireEvent.click(screen.getByRole('button', { name: 'Plan' }));
    fireEvent.click(screen.getByRole('button', { name: 'select plan a' }));
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-tab', 'plan');
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-plan', '/plans/a.md');

    routeSessionId = 'channel-other';
    chatStoreState.activeSessionId = 'channel-other';
    vi.useFakeTimers();
    view.rerender(<ChatPage />);
    act(() => {
      vi.advanceTimersByTime(400);
    });
    vi.useRealTimers();
    expect(screen.queryByTestId('inspector-panel')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTitle('Show Task Status Panel'));
    fireEvent.click(screen.getByRole('button', { name: 'Changes' }));
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-tab', 'changes');

    routeSessionId = 'channel-l2';
    chatStoreState.activeSessionId = 'channel-l2';
    view.rerender(<ChatPage />);
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-tab', 'plan');
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-plan', '/plans/a.md');

    view.unmount();
    view = render(<ChatPage />);
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-tab', 'plan');
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-plan', '/plans/a.md');

    routeSessionId = 'channel-other';
    chatStoreState.activeSessionId = 'channel-other';
    view.rerender(<ChatPage />);
    expect(screen.getByTestId('inspector-panel')).toHaveAttribute('data-tab', 'changes');
  });

  it("restores and updates panel width for the active session", () => {
    useInspectorStateStore.getState().updateSession('channel-l2', {
      open: true,
      panelWidth: 444,
    });

    render(<ChatPage />);

    expect(mocks.resizablePaneArgs.inspectorWidth).toBe(444);
    mocks.resizablePaneArgs.onInspectorWidthChange?.(512);
    expect(useInspectorStateStore.getState().sessions['channel-l2']?.panelWidth).toBe(512);
  });

  it("clamps restored panel width against the live split container", async () => {
    const { clampInspectorWidthToContainer } = await vi.importActual<
      typeof import('@/hooks/useResizablePanes')
    >('@/hooks/useResizablePanes');

    expect(clampInspectorWidthToContainer(1_200, 800)).toBe(480);
    expect(clampInspectorWidthToContainer(0, 800)).toBe(200);
  });

  it("invalidates stale file state when the session project changes while closed", async () => {
    useInspectorStateStore.getState().updateSession('channel-l2', {
      projectPath: '/work/old',
      expandedDirectories: ['src'],
      selectedFile: 'src/old.ts',
    });
    chatStoreState.sessions[0].project_path = '/work/new';

    render(<ChatPage />);

    await waitFor(() => {
      expect(useInspectorStateStore.getState().sessions['channel-l2']).toMatchObject({
        projectPath: '/work/new',
        expandedDirectories: [],
        selectedFile: null,
      });
    });
  });

  it("does not overwrite hydrated Inspector state before delayed session metadata loads", async () => {
    useInspectorStateStore.getState().updateSession('channel-l2', {
      open: true,
      tab: 'plan',
      selectedPlan: '/plans/a.md',
      projectPath: '/work/project',
      expandedDirectories: ['src'],
      selectedFile: 'src/main.ts',
    });
    chatStoreState.sessions = [];
    chatStoreState.sessionsLoading = true;
    chatStoreState.sessionsLoaded = false;

    const view = render(<ChatPage />);

    expect(useInspectorStateStore.getState().sessions['channel-l2']).toMatchObject({
      tab: 'plan',
      selectedPlan: '/plans/a.md',
      projectPath: '/work/project',
      expandedDirectories: ['src'],
      selectedFile: 'src/main.ts',
    });

    chatStoreState.sessions = [{
      id: 'channel-l2',
      group: 'team',
      agent_instance_id: 'l2-instance',
      agent_name: 'Channel L2',
      project_path: '/work/project',
      plans: ['/plans/a.md'],
    }];
    chatStoreState.sessionsLoading = false;
    chatStoreState.sessionsLoaded = true;
    view.rerender(<ChatPage />);

    await waitFor(() => {
      expect(useInspectorStateStore.getState().sessions['channel-l2']).toMatchObject({
        tab: 'plan',
        selectedPlan: '/plans/a.md',
        projectPath: '/work/project',
        expandedDirectories: ['src'],
        selectedFile: 'src/main.ts',
      });
    });
  });

  it("does not copy the previous session project while target metadata is delayed", async () => {
    chatStoreState.sessions[0].project_path = '/work/first';
    useInspectorStateStore.getState().updateSession('channel-other', {
      projectPath: '/work/second',
      expandedDirectories: ['src'],
      selectedFile: 'src/second.ts',
    });
    const view = render(<ChatPage />);
    await waitFor(() => {
      expect(useInspectorStateStore.getState().sessions['channel-l2']?.projectPath).toBe(
        '/work/first',
      );
    });

    routeSessionId = 'channel-other';
    chatStoreState.activeSessionId = 'channel-other';
    chatStoreState.sessions = chatStoreState.sessions.filter(
      (session) => session.id !== 'channel-other',
    );
    chatStoreState.sessionsLoading = true;
    chatStoreState.sessionsLoaded = false;
    view.rerender(<ChatPage />);

    expect(useInspectorStateStore.getState().sessions['channel-other']).toMatchObject({
      projectPath: '/work/second',
      expandedDirectories: ['src'],
      selectedFile: 'src/second.ts',
    });

    chatStoreState.sessions.push({
      id: 'channel-other',
      group: 'team',
      agent_instance_id: 'l2-other',
      agent_name: 'Channel Other',
      project_path: '',
      plans: ['/plans/other.md'],
    });
    chatStoreState.sessionsLoading = false;
    chatStoreState.sessionsLoaded = true;
    view.rerender(<ChatPage />);

    await waitFor(() => {
      expect(useInspectorStateStore.getState().sessions['channel-other']).toMatchObject({
        projectPath: '',
        expandedDirectories: [],
        selectedFile: null,
      });
    });
  });

  it.each([false, true])("passes Team request metadata through the shared input (design mode %s)", async (designMode) => {
    mocks.runtimeStoreState.isDesignMode = designMode;
    setViewport(1440, 900);
    chatStoreState.messages["channel-l2"] = [{
      id: "user-1",
      role: "user",
      timestamp: "2026-10-13T15:42:00+08:00",
      segments: [{ type: "content", text: "current prompt" }],
    }];
    chatStoreState.streamingSessions = { "channel-l2": true };
    chatStoreState.routeSessions = {
      "channel-l2": {
        requestId: "req-team",
        modelId: "team-model",
      },
    };

    render(<ChatPage />);

    await screen.findByTestId("chat-input");
    if (designMode) expect(screen.getByTestId("design-panel")).toBeInTheDocument();
    expect(mocks.chatInputProps).toMatchObject({
      modelName: "team-model",
      processing: true,
    });
  });

  it("keeps a deleted team's chat readable but not continuable", async () => {
    chatStoreState.sessions[0].group = "retired";
    chatStoreState.messages["channel-l2"] = [{
      id: "user-1",
      role: "user",
      timestamp: "2026-10-13T15:42:00+08:00",
      segments: [{ type: "content", text: "earlier work" }],
    }];

    render(<ChatPage />);

    expect(await screen.findByTestId("retired-team-notice")).toHaveTextContent("chat.retiredTeamNotice");
    expect(screen.getByText("earlier work")).toBeInTheDocument();
    expect(screen.queryByTestId("chat-input")).not.toBeInTheDocument();
  });

  it("does not attach an unscoped L2 channel stream to local history", async () => {
    render(<ChatPage />);

    await waitFor(() =>
      expect(screen.queryByText("channel L2 live output")).not.toBeInTheDocument(),
    );
  });

  it("starts the chat from the welcome screen with the model chosen there", async () => {
    routeSessionId = "";
    chatStoreState.activeSessionId = null;
    chatStoreState.sessions = [];
    chatStoreState.drafts = [];
    chatStoreState.pendingModel = { provider_id: "tencent", model_id: "kimi-k3" };
    mocks.createL2Session.mockResolvedValueOnce("l2:from-welcome");

    render(<ChatPage />);

    await mocks.chatInputProps.onSend?.("hello", undefined, "team", "/repo");

    expect(mocks.createL2Session).toHaveBeenCalledWith("team", "/repo", {
      provider_id: "tencent",
      model_id: "kimi-k3",
    }, undefined);
    expect(mocks.chatStreamSend).toHaveBeenCalled();
  });

  it("keeps the project binding when the first turn resolves the working directory", async () => {
    const id = "draft:linked";
    routeSessionId = chatStoreState.activeSessionId = id;
    chatStoreState.drafts = [
      { id, group: "team", project_path: "/link", project_id: "repo", draft: true },
    ];
    mocks.createL2Session.mockResolvedValueOnce("channel-l2");
    const view = render(<ChatPage />);
    await mocks.chatInputProps.onSend?.("hello", undefined, "team", "/link");
    expect(mocks.createL2Session).toHaveBeenCalledWith("team", "/link", null, "repo");

    routeSessionId = chatStoreState.activeSessionId = "channel-l2";
    chatStoreState.drafts = [];
    Object.assign(chatStoreState.sessions[0], { project_id: "repo", project_path: "/real/repo" });
    view.rerender(<ChatPage />);
    await waitFor(() => expect(mocks.chatInputProps).toMatchObject({
      selectedProjectId: "repo",
      selectedProjectPath: "/real/repo",
    }));
  });

  it("drops the draft project id when the user clears the project before sending", async () => {
    const id = "draft:clear-project";
    routeSessionId = id;
    chatStoreState.activeSessionId = id;
    chatStoreState.sessions = [];
    chatStoreState.drafts = [
      { id, group: "team", project_path: "/repo", project_id: "repo", draft: true },
    ];
    mocks.createL2Session.mockResolvedValueOnce("l2:projectless");
    render(<ChatPage />);
    await mocks.chatInputProps.onSend?.("hello", undefined, "team", undefined);
    expect(mocks.createL2Session).toHaveBeenCalledWith("team", "", null, undefined);
  });

  it("creates the session with the model chosen while it was only a placeholder", async () => {
    const draftId = "draft:model-placeholder";
    routeSessionId = draftId;
    chatStoreState.activeSessionId = draftId;
    chatStoreState.sessions = [];
    chatStoreState.drafts = [
      {
        id: draftId,
        group: "team",
        project_path: "/repo",
        draft: true,
        model: { provider_id: "tencent", model_id: "kimi-k3" },
      },
    ];
    mocks.createL2Session.mockResolvedValueOnce("l2:new-session");

    render(<ChatPage />);

    await mocks.chatInputProps.onSend?.("hello", undefined, "team", "/repo");

    // The placeholder's choice travels into the creation call, which applies it
    // before the session becomes active.
    expect(mocks.createL2Session).toHaveBeenCalledWith("team", "/repo", {
      provider_id: "tencent",
      model_id: "kimi-k3",
    }, undefined);
    expect(mocks.chatStreamSend).toHaveBeenCalledWith(
      "hello",
      undefined,
      "l2:new-session",
      undefined,
      undefined,
      false,
    );
  });

  it("keeps a new placeholder when the route still reports the previous chat", () => {
    // "New chat" activates the placeholder before navigate() lands, so the route
    // still names the previous chat for one render. Switching back to it there
    // dropped the placeholder, and the composer's model choice had nowhere to go.
    routeSessionId = "channel-l2";
    chatStoreState.activeSessionId = "channel-l2";

    const { rerender } = render(<ChatPage />);
    mocks.setActiveSession.mockClear();

    chatStoreState.activeSessionId = "draft:fresh";
    chatStoreState.drafts = [
      { id: "draft:fresh", group: "team", project_path: "", draft: true },
    ];
    rerender(<ChatPage />);

    expect(mocks.setActiveSession).not.toHaveBeenCalled();

    // The route catches up with the placeholder it just created.
    routeSessionId = "draft:fresh";
    rerender(<ChatPage />);

    expect(mocks.setActiveSession).toHaveBeenCalledWith("draft:fresh");
  });

  it("opens and closes the workspace in a draft conversation before sending", async () => {
    const draftId = "draft:workspace";
    routeSessionId = draftId;
    chatStoreState.activeSessionId = draftId;
    chatStoreState.sessions = [];
    chatStoreState.drafts = [
      { id: draftId, group: "team", project_path: "/repo", draft: true },
    ];

    render(<ChatPage />);

    fireEvent.click(screen.getByTitle("Show Task Status Panel"));
    expect(await screen.findByTestId("inspector-panel")).toBeVisible();

    fireEvent.click(screen.getByTitle("Close Panel"));
    await waitFor(() =>
      expect(screen.queryByTestId("inspector-panel")).not.toBeInTheDocument(),
    );
    expect(screen.getByTitle("Show Task Status Panel")).toBeInTheDocument();
  });

  it("exits persisted Design Mode on Phone without mounting the design panel", async () => {
    mocks.runtimeStoreState.isDesignMode = true;
    setViewport(719, 800);

    render(<ChatPage />);

    await waitFor(() => expect(mocks.runtimeStoreState.setDesignMode).toHaveBeenCalledWith(false));
    expect(screen.queryByTestId("design-panel")).not.toBeInTheDocument();
  });

  it("renders Pad portrait as a single-pane design layout", async () => {
    mocks.runtimeStoreState.isDesignMode = true;
    setViewport(999, 800);

    render(<ChatPage />);

    expect(await screen.findByTestId("design-panel")).toBeInTheDocument();
    expect(screen.getByTestId("design-panel").parentElement?.parentElement).toHaveClass("flex-col");
    expect(screen.getByTestId("design-panel")).toHaveAttribute("data-design-mode", "true");
    expect(mocks.designPanelProps.onResizeStart).toBeUndefined();
  });

  it("renders Pad landscape as a split-pane design layout", async () => {
    mocks.runtimeStoreState.isDesignMode = true;
    setViewport(1000, 800);

    render(<ChatPage />);

    expect(await screen.findByTestId("design-panel")).toBeInTheDocument();
    expect(screen.getByTestId("design-panel").closest("[data-design-layout]")).toHaveAttribute(
      "data-design-layout",
      "split",
    );
    expect(mocks.designPanelProps.onResizeStart).toEqual(expect.any(Function));
  });

  it("clears persisted Design Mode across a mounted Phone downgrade without resetting design data or re-entering", async () => {
    localStorage.setItem("design-data-sentinel", "keep-me");
    mocks.runtimeStoreState.isDesignMode = true;
    setViewport(1000, 800);

    render(<ChatPage />);

    const panel = await screen.findByTestId("design-panel");
    mocks.designPanelProps.onDesignContextChange?.({
      activeDesignFile: "/workspace/design.html",
      hasDrawings: true,
    });

    setViewport(1000, 599);
    await waitFor(() => {
      expect(screen.queryByTestId("design-panel")).not.toBeInTheDocument();
      expect(mocks.runtimeStoreState.setDesignMode).toHaveBeenCalledWith(false);
    });
    expect(panel).not.toBeInTheDocument();
    expect(localStorage.getItem("design-data-sentinel")).toBe("keep-me");

    // The exact height boundary is capable again, but the user must opt back in.
    setViewport(1000, 600);
    expect(screen.queryByTestId("design-panel")).not.toBeInTheDocument();

    // Orientation changes use the same capability path and must not re-enter.
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 720 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 600 });
    window.dispatchEvent(new Event("orientationchange"));
    expect(screen.queryByTestId("design-panel")).not.toBeInTheDocument();

    await mocks.chatInputProps.onSend?.("ordinary message", undefined, undefined, undefined, {
      file_path: "/workspace/stale.html",
      selector: "#stale",
    });
    expect(mocks.chatStreamSend).toHaveBeenCalledWith(
      "ordinary message",
      undefined,
      "channel-l2",
      undefined,
      undefined,
      false,
    );
  });
});
