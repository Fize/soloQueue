import { useEffect, useState, useCallback, useRef, useMemo } from 'react'
import { createPortal } from 'react-dom'
import { useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Plus,
  Trash2,
  Bot,
  FolderOpen,
  Folder,
  FolderPlus,
  ChevronRight,
  ChevronDown,
  ChevronUp,
  Loader2,
  MoreHorizontal,
  Pencil,
} from 'lucide-react'
import { useChatStore, isDraftSessionId } from '@/stores/chatStore'
import { useAgentStore } from '@/stores/agentStore'
import { useConnectionStore } from '@/stores/connectionStore'
import { BackendUnavailable } from '@/components/BackendUnavailable'
import { ProjectDialog } from '@/components/ProjectDialog'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { listL2Groups, listProjects, deleteProject } from '@/lib/api'
import { defaultTeamForProject, isRetiredTeam } from '@/lib/projectTeams'
import type { ChatSession, Project } from '@/types'
import { cn, pathsMatch } from '@/lib/utils'
import { Tooltip, TooltipTrigger, TooltipContent, TooltipProvider } from '@/components/ui/tooltip'
import { useTranslation } from '@/lib/i18n'

// v2: the tree is keyed by project instead of team; the v1 team-keyed state
// no longer maps onto any row, so it is ignored rather than migrated.
const TREE_STATE_KEY = 'soloqueue_session_tree_state_v2'

/** Bucket key for sessions that are not inside any known project. */
export const NO_PROJECT_KEY = '__no_project__'

interface TreeState {
  projects: Record<string, boolean>
  lists: Record<string, boolean>
}

function loadTreeState(): TreeState | null {
  try {
    const raw = localStorage.getItem(TREE_STATE_KEY)
    if (!raw) return null
    const v = JSON.parse(raw)
    if (!v || typeof v !== 'object') return null
    return { projects: v.projects ?? {}, lists: v.lists ?? {} }
  } catch {
    return null
  }
}

interface TreeData {
  /** Teams that can run a conversation; every team works in every project. */
  groupNames: string[]
  /** False until the team list loaded, so no session is shown as retired early. */
  groupsLoaded: boolean
  projects: Project[]
  /** False until the project list loaded, so "no projects" never flashes. */
  projectsLoaded: boolean
}

const EMPTY_TREE_DATA: TreeData = {
  groupNames: [],
  groupsLoaded: false,
  projects: [],
  projectsLoaded: false,
}

interface ProjectBucket {
  key: string
  project: Project | null
  sessions: ChatSession[]
}

// VISIBLE_SESSION_COUNT: max sessions shown before the "Show N more" affordance appears.
const VISIBLE_SESSION_COUNT = 5

interface SessionTreeProps {
  /** Whether the project list is shown; the section header always is. */
  open?: boolean
  onToggle?: () => void
  /** Highlights the header while a chat route is shown. */
  active?: boolean
}

export function SessionTree({ open = true, onToggle, active = false }: SessionTreeProps = {}) {
  const navigate = useNavigate()
  const sessions = useChatStore((s) => s.sessions)
  const drafts = useChatStore((s) => s.drafts)
  const sessionsLoading = useChatStore((s) => s.sessionsLoading)
  const activeSessionId = useChatStore((s) => s.activeSessionId)
  const streamingSessions = useChatStore((s) => s.streamingSessions)
  const loadSessions = useChatStore((s) => s.loadSessions)
  const deleteL2Session = useChatStore((s) => s.deleteL2Session)
  const setActiveSession = useChatStore((s) => s.setActiveSession)
  const beginDraft = useChatStore((s) => s.beginDraft)
  const clearDraft = useChatStore((s) => s.clearDraft)

  const fetchLiveAgents = useAgentStore((s) => s.fetchLiveAgents)
  const backendRunning = useConnectionStore((s) => s.backendStatus.running)

  const [data, setData] = useState<TreeData>(EMPTY_TREE_DATA)
  // Projects are collapsed by default; the active session's project opens.
  // Restored from localStorage so a refresh keeps the last tree state.
  const [restored] = useState(loadTreeState)
  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>(
    () => restored?.projects ?? {}
  )
  // Per-bucket "show all" disclosure for session lists > VISIBLE_SESSION_COUNT.
  const [expandedSessionLists, setExpandedSessionLists] = useState<Record<string, boolean>>(
    () => restored?.lists ?? {}
  )
  // When state was restored, the first focus pass must not overwrite it.
  const skipFirstFocusRef = useRef(restored !== null)

  useEffect(() => {
    try {
      localStorage.setItem(
        TREE_STATE_KEY,
        JSON.stringify({ projects: expandedProjects, lists: expandedSessionLists })
      )
    } catch {
      // best-effort persistence
    }
  }, [expandedProjects, expandedSessionLists])
  const focusedSessionPathRef = useRef<string | null>(null)

  const { t } = useTranslation()

  // Placeholder sessions live next to real ones so every bucket renders and
  // orders them with the same code.
  const allSessions = useMemo(() => [...drafts, ...sessions], [drafts, sessions])

  const loadTreeData = useCallback(async () => {
    const [groups, projects] = await Promise.allSettled([listL2Groups(), listProjects()])
    setData((prev) => ({
      groupNames: groups.status === 'fulfilled' ? groups.value : prev.groupNames,
      groupsLoaded: groups.status === 'fulfilled' || prev.groupsLoaded,
      projects:
        projects.status === 'fulfilled'
          ? [...projects.value].sort((a, b) => a.name.localeCompare(b.name))
          : prev.projects,
      projectsLoaded: projects.status === 'fulfilled' || prev.projectsLoaded,
    }))
  }, [])

  // Refetch when the backend transitions to running. If the backend isn't
  // ready on the first pass the loaders fail silently and this effect picks
  // the data up once `running` flips — loadTreeData is local state the
  // App-level auto-retry cannot reach.
  useEffect(() => {
    // Initial tree load synchronizes local state from the session API.
    loadSessions()
    // The project listing also hydrates local tree state from the API.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    loadTreeData()
    fetchLiveAgents()
  }, [backendRunning])

  // A session's registered project wins; the path is the fallback for
  // sessions created before project ids were recorded. Errand sessions work in
  // a worktree outside the project directory, so only the id places them.
  const projectKeyFor = useCallback(
    (s: Pick<ChatSession, 'project_id' | 'project_path'>) => {
      if (s.project_id && data.projects.some((p) => p.id === s.project_id)) return s.project_id
      if (!s.project_path) return NO_PROJECT_KEY
      const proj = data.projects.find((p) => pathsMatch(s.project_path!, p.path))
      return proj ? proj.id : NO_PROJECT_KEY
    },
    [data.projects]
  )

  // Bucket L2 sessions by project. Ordering inside a bucket is owned by the
  // store (server order + local activity touches); filter() keeps it intact.
  const buckets = useMemo<ProjectBucket[]>(() => {
    const l2 = allSessions.filter((s) => s.type === 'l2')
    const byKey: Record<string, ChatSession[]> = {}
    for (const s of l2) {
      const key = projectKeyFor(s)
      if (!byKey[key]) byKey[key] = []
      byKey[key].push(s)
    }
    const result: ProjectBucket[] = data.projects.map((p) => ({
      key: p.id,
      project: p,
      sessions: byKey[p.id] || [],
    }))
    // Sessions outside every known project stay reachable at the bottom; there
    // is deliberately no way to start a new one here.
    if (byKey[NO_PROJECT_KEY]?.length) {
      result.push({ key: NO_PROJECT_KEY, project: null, sessions: byKey[NO_PROJECT_KEY] })
    }
    return result
  }, [allSessions, data.projects, projectKeyFor])

  // On active session change: open its project and collapse the others.
  // Preserves each bucket's own "show all" flag.
  useEffect(() => {
    if (!activeSessionId) {
      focusedSessionPathRef.current = null
      return
    }
    if (allSessions.length === 0) return
    const s = allSessions.find((x) => x.id === activeSessionId)
    if (!s) return
    const activeKey = projectKeyFor(s)
    // Wait for the project list before deciding a session has no project.
    if (activeKey === NO_PROJECT_KEY && (s.project_path || s.project_id) && data.projects.length === 0) return
    const focusedPath = `${activeSessionId}:${activeKey}`
    if (focusedSessionPathRef.current === focusedPath) return
    focusedSessionPathRef.current = focusedPath
    if (skipFirstFocusRef.current) {
      skipFirstFocusRef.current = false
      return
    }

    setExpandedProjects((prev) => {
      let changed = false
      const next = { ...prev }
      for (const b of buckets) {
        const target = b.key === activeKey
        if (next[b.key] !== target) {
          next[b.key] = target
          changed = true
        }
      }
      return changed ? next : prev
    })
    // Scroll after state settles (next frame)
    requestAnimationFrame(() => {
      const el = document.querySelector(`[data-session-id="${activeSessionId}"]`)
      if (el) {
        el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
      }
    })
  }, [activeSessionId, allSessions, buckets, data.projects.length, projectKeyFor])

  // Unstarted new chats are labelled differently from an already-started
  // session whose title has not been generated yet.
  const sessionLabel = useCallback(
    (s: ChatSession) => s.name || (s.draft ? t('sessionTree.draftLabel') : 'New chat'),
    [t]
  )

  const defaultTeamFor = useCallback(
    (proj: Project) => defaultTeamForProject(proj.path, data.groupNames, sessions),
    [data.groupNames, sessions]
  )

  // ─── Project management (lives here, where projects are used) ───
  const [projectDialog, setProjectDialog] = useState<{ open: boolean; project: Project | null }>({
    open: false,
    project: null,
  })
  const [deleteTarget, setDeleteTarget] = useState<Project | null>(null)
  const [deleting, setDeleting] = useState(false)

  const openProjectDialog = (project: Project | null) => setProjectDialog({ open: true, project })

  const handleProjectSaved = useCallback(
    async (saved: Project) => {
      await loadTreeData()
      // Sessions follow the project's directory; a moved path changes which
      // sessions belong to it, so refresh them too.
      loadSessions()
      setExpandedProjects((prev) => (prev[saved.id] ? prev : { ...prev, [saved.id]: true }))
    },
    [loadTreeData, loadSessions]
  )

  const sessionsInProject = useCallback(
    (proj: Project) =>
      allSessions.filter((s) => s.type === 'l2' && projectKeyFor(s) === proj.id),
    [allSessions, projectKeyFor]
  )

  const confirmDeleteProject = useCallback(async () => {
    if (!deleteTarget) return
    const target = deleteTarget
    const affected = sessionsInProject(target)
    setDeleting(true)
    try {
      await deleteProject(target.id)
      for (const s of affected) if (s.draft) clearDraft(s.id)
      const activeWasInside = affected.some((s) => s.id === activeSessionId)
      await Promise.all([loadSessions(), loadTreeData()])
      if (activeWasInside) navigate('/chat')
      setDeleteTarget(null)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('sessionTree.deleteProjectFailed'))
    } finally {
      setDeleting(false)
    }
  }, [
    deleteTarget,
    sessionsInProject,
    clearDraft,
    activeSessionId,
    loadSessions,
    loadTreeData,
    navigate,
    t,
  ])

  const deleteCount = deleteTarget
    ? sessionsInProject(deleteTarget).filter((s) => !s.draft).length
    : 0
  const projectDialogs = (
    <>
      <ProjectDialog
        key={`${projectDialog.open}:${projectDialog.project?.id || 'new'}`}
        open={projectDialog.open}
        onOpenChange={(open) => setProjectDialog((prev) => ({ ...prev, open }))}
        onSave={handleProjectSaved}
        editProject={projectDialog.project}
      />
      <ConfirmDialog
        open={!!deleteTarget}
        onOpenChange={(open) => {
          if (!open && !deleting) setDeleteTarget(null)
        }}
        title={t('sessionTree.deleteProjectTitle', { name: deleteTarget?.name ?? '' })}
        message={
          deleteCount > 0
            ? t('sessionTree.deleteProjectMessage', { count: deleteCount })
            : t('sessionTree.deleteProjectMessageEmpty')
        }
        destructive
        loading={deleting}
        onConfirm={confirmDeleteProject}
        confirmLabel={t('sessionTree.deleteProject')}
      />
    </>
  )

  const handleNewSession = useCallback(
    (proj: Project) => {
      const team = defaultTeamFor(proj)
      if (!team) return
      // No backend call: the session is created when the first message is sent,
      // so an abandoned new chat disappears without leaving anything behind.
      const draftId = beginDraft(team, proj.path, proj.id)
      setExpandedProjects((prev) => (prev[proj.id] ? prev : { ...prev, [proj.id]: true }))
      navigate(`/chat/${draftId}`)
    },
    [beginDraft, defaultTeamFor, navigate]
  )

  const handleDelete = useCallback(
    async (e: React.MouseEvent, id: string) => {
      e.stopPropagation()
      if (streamingSessions[id]) return
      // A placeholder never reached the backend: discarding it is purely local.
      if (isDraftSessionId(id)) {
        clearDraft(id)
        if (activeSessionId === id) navigate('/chat')
        return
      }
      await deleteL2Session(id)
      if (activeSessionId === id) {
        // The store keeps the list ordered; the next entry is the new default.
        const remaining = allSessions.filter((s) => s.id !== id && s.type === 'l2')
        if (remaining.length > 0) {
          navigate(`/chat/${remaining[0].id}`)
        } else {
          navigate('/chat')
        }
      }
    },
    [streamingSessions, clearDraft, deleteL2Session, activeSessionId, allSessions, navigate]
  )

  const toggleProject = (key: string) =>
    setExpandedProjects((prev) => ({ ...prev, [key]: !prev[key] }))
  const isProjExp = (key: string) => expandedProjects[key] === true
  const toggleList = (key: string) =>
    setExpandedSessionLists((prev) => ({ ...prev, [key]: !prev[key] }))

  const hasData = data.groupNames.length > 0 || data.projects.length > 0

  const renderBody = () => {
    // Empty-tree loading state: visible when the first load is still in flight
    // AND we don't have anything to show yet. Once the user has data, a refresh
    // doesn't show this placeholder (the Sidebar toggle spinner handles that).
    if (sessionsLoading && sessions.length === 0 && !hasData) {
      return (
        <div
          className="flex items-center gap-2 pl-3 pr-2 py-2 text-[11px] text-muted-foreground/70"
          role="status"
          aria-live="polite"
        >
          <Loader2 className="h-3.5 w-3.5 animate-spin text-signal/70 shrink-0" />
          <span>{t('sessionTree.loading')}</span>
        </div>
      )
    }

    // Stale-empty state: the initial load finished with nothing AND the backend
    // isn't running. Without this, the user stares at an empty tree.
    if (!sessionsLoading && !hasData && sessions.length === 0 && !backendRunning) {
      return (
        <BackendUnavailable
          onRetry={() => {
            loadSessions()
            loadTreeData()
          }}
        />
      )
    }

    if (buckets.length === 0) {
      if (!data.projectsLoaded) return null
      return (
        <div className="flex flex-col gap-1 pl-3 pr-2 py-2 text-[11px] text-muted-foreground/70">
          <span>{t('sessionTree.noProjects')}</span>
          <button
            type="button"
            onClick={() => openProjectDialog(null)}
            className="self-start text-primary hover:underline underline-offset-2 cursor-pointer"
          >
            {t('sessionTree.addProject')}
          </button>
        </div>
      )
    }

    const renderSessionRow = (s: ChatSession, showTeam: boolean) => {
      // A deleted team's sessions are history: always say so, so the row
      // explains why the chat can be read but not continued.
      const retired = data.groupsLoaded && isRetiredTeam(s.group, data.groupNames)
      const meta = retired
        ? t('sessionTree.retiredTeam', { team: s.group ?? '' })
        : showTeam
          ? s.group
          : undefined
      return (
        <TreeItem
          key={s.id}
          draft={!!s.draft}
          sessionId={s.id}
          label={sessionLabel(s)}
          meta={meta}
          isPast={s.name ? s.name.startsWith('Past') : false}
          active={activeSessionId === s.id}
          onClick={() => {
            setActiveSession(s.id)
            navigate(`/chat/${s.id}`)
          }}
          onDelete={(e) => handleDelete(e, s.id)}
          disabled={!!streamingSessions[s.id]}
          indent={1}
        />
      )
    }

    return (
      <div className="flex flex-col py-1 space-y-0.5 select-none">
        {buckets.map((bucket) => {
          const { key, project, sessions: bucketSessions } = bucket
          const expanded = isProjExp(key)
          const name = project ? project.name : t('sessionTree.noProject')
          const team = project ? defaultTeamFor(project) : undefined
          // The team is only worth showing when the project mixes several.
          const showTeam = new Set(bucketSessions.map((s) => s.group)).size > 1
          const visible = bucketSessions.slice(0, VISIBLE_SESSION_COUNT)
          const hidden = bucketSessions.slice(VISIBLE_SESSION_COUNT)
          const listExpanded = expandedSessionLists[key] === true
          const FolderIcon = expanded ? FolderOpen : Folder

          return (
            <div key={key} className="space-y-0.5">
              {/* Project row */}
              <div
                className={cn(
                  'group/proj flex items-center gap-2 w-full pl-3 pr-2 py-1 text-xs rounded-md transition-colors hover:bg-muted/20',
                  project
                    ? 'text-muted-foreground hover:text-foreground'
                    : 'text-muted-foreground/60'
                )}
              >
                <button
                  type="button"
                  onClick={() => toggleProject(key)}
                  aria-expanded={expanded}
                  className="flex flex-1 min-w-0 items-center gap-2 text-left cursor-pointer"
                >
                  {bucketSessions.length > 0 ? (
                    expanded ? (
                      <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground/70" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/70" />
                    )
                  ) : (
                    <span className="w-3.5 shrink-0" />
                  )}
                  <FolderIcon className="h-3.5 w-3.5 shrink-0 opacity-70" />
                  <span className="flex-1 truncate font-medium">{name}</span>
                </button>
                {project && (
                  <>
                    <button
                      type="button"
                      onClick={() => handleNewSession(project)}
                      disabled={!team}
                      className="p-0.5 rounded hover:bg-muted-foreground/20 text-muted-foreground hover:text-foreground transition-colors cursor-pointer opacity-0 group-hover/proj:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100 disabled:cursor-not-allowed disabled:hover:bg-transparent"
                      title={
                        team
                          ? t('sessionTree.newInProject', { project: project.name, team })
                          : t('sessionTree.noTeams')
                      }
                      aria-label={t('sessionTree.newInProject', {
                        project: project.name,
                        team: team || '',
                      })}
                    >
                      <Plus className="h-3 w-3" />
                    </button>
                    <ProjectActions
                      project={project}
                      onEdit={() => openProjectDialog(project)}
                      onDelete={() => setDeleteTarget(project)}
                    />
                  </>
                )}
              </div>

              {/* Sessions in this project */}
              {expanded && bucketSessions.length > 0 && (
                <div className="space-y-0.5 mt-0.5">
                  {visible.map((s) => renderSessionRow(s, showTeam))}
                  {listExpanded && hidden.map((s) => renderSessionRow(s, showTeam))}
                  {hidden.length > 0 && (
                    <button
                      type="button"
                      onClick={() => toggleList(key)}
                      aria-expanded={listExpanded}
                      aria-label={
                        listExpanded
                          ? t('sessionTree.showLess')
                          : t('sessionTree.showMore', { count: hidden.length })
                      }
                      className="w-full flex items-center gap-1.5 pl-[28px] pr-3 py-1 rounded-md text-[11px] text-muted-foreground/60 hover:text-foreground hover:bg-muted/20 transition-colors cursor-pointer"
                    >
                      {listExpanded ? (
                        <ChevronUp className="h-3 w-3 shrink-0" />
                      ) : (
                        <ChevronDown className="h-3 w-3 shrink-0" />
                      )}
                      <span>
                        {listExpanded
                          ? t('sessionTree.showLess')
                          : t('sessionTree.showMore', { count: hidden.length })}
                      </span>
                    </button>
                  )}
                </div>
              )}
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <div className="space-y-0.5">
      {/* Section header: the collapse toggle and the add-project action are
          siblings (a button cannot contain a button). "Add project" lives
          here, at a fixed place, instead of at the end of a list whose length
          moves it — and it stays visible because it is the only way in. */}
      <div
        className={cn(
          'flex items-center rounded-lg transition-all duration-150 w-full',
          active ? 'bg-primary text-white shadow-sm' : 'text-foreground hover:bg-foreground/5'
        )}
      >
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={open}
          title={t('sidebar.newChatShortcut')}
          className={cn(
            'flex flex-1 min-w-0 items-center gap-2 pl-2.5 py-1.5 text-xs font-medium cursor-pointer text-left',
            active ? 'font-semibold' : open ? '' : 'text-muted-foreground hover:text-foreground'
          )}
        >
          <FolderOpen className="h-3.5 w-3.5 shrink-0" />
          <span className="flex-1 truncate">{t('sidebar.projects')}</span>
          {sessionsLoading ? (
            <Loader2
              className="h-3 w-3 shrink-0 opacity-70 animate-spin"
              aria-label={t('sessionTree.loading')}
              role="status"
            />
          ) : open ? (
            <ChevronDown className="h-3 w-3 shrink-0 opacity-70" />
          ) : (
            <ChevronRight className="h-3 w-3 shrink-0 opacity-70" />
          )}
        </button>
        <button
          type="button"
          onClick={() => openProjectDialog(null)}
          title={t('sessionTree.addProject')}
          aria-label={t('sessionTree.addProject')}
          className={cn(
            'mx-1 p-1 rounded-md transition-colors cursor-pointer',
            active
              ? 'text-white/80 hover:text-white hover:bg-white/15'
              : 'text-muted-foreground/70 hover:text-foreground hover:bg-foreground/10'
          )}
        >
          <FolderPlus className="h-3.5 w-3.5" />
        </button>
      </div>

      {open && <div className="pr-1 py-1">{renderBody()}</div>}
      {projectDialogs}
    </div>
  )
}

// ─── Project row actions (edit / delete) ──────────────────────────────────
function ProjectActions({
  project,
  onEdit,
  onDelete,
}: {
  project: Project
  onEdit: () => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  const buttonRef = useRef<HTMLButtonElement>(null)
  // The menu is portaled with fixed coordinates: the sidebar scrolls and would
  // clip an absolutely positioned menu near its bottom edge.
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)

  useEffect(() => {
    if (!pos) return
    const onPointer = (e: MouseEvent) => {
      if (!(e.target as HTMLElement | null)?.closest('[data-project-menu]')) setPos(null)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setPos(null)
    }
    document.addEventListener('mousedown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onPointer)
      document.removeEventListener('keydown', onKey)
    }
  }, [pos])

  const toggle = () => {
    if (pos) {
      setPos(null)
      return
    }
    const rect = buttonRef.current?.getBoundingClientRect()
    if (!rect) return
    const width = 160
    setPos({
      top: Math.min(rect.bottom + 4, window.innerHeight - 88),
      left: Math.max(8, Math.min(rect.right - width, window.innerWidth - width - 8)),
    })
  }

  const choose = (action: () => void) => {
    setPos(null)
    action()
  }

  return (
    <>
      <button
        ref={buttonRef}
        type="button"
        data-project-menu
        onClick={toggle}
        aria-haspopup="menu"
        aria-expanded={!!pos}
        aria-label={t('sessionTree.projectActions', { project: project.name })}
        className={cn(
          'p-0.5 rounded hover:bg-muted-foreground/20 text-muted-foreground hover:text-foreground transition-colors cursor-pointer focus-visible:opacity-100',
          pos
            ? 'opacity-100'
            : 'opacity-0 group-hover/proj:opacity-100 [@media(hover:none)]:opacity-100'
        )}
      >
        <MoreHorizontal className="h-3 w-3" />
      </button>
      {pos &&
        createPortal(
          <div
            data-project-menu
            role="menu"
            className="fixed z-50 w-40 rounded-lg border border-border bg-popover p-1 shadow-lg"
            style={{ top: pos.top, left: pos.left }}
          >
            <button
              type="button"
              role="menuitem"
              onClick={() => choose(onEdit)}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-foreground hover:bg-muted cursor-pointer"
            >
              <Pencil className="h-3 w-3" />
              {t('sessionTree.editProject')}
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => choose(onDelete)}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-destructive hover:bg-destructive/10 cursor-pointer"
            >
              <Trash2 className="h-3 w-3" />
              {t('sessionTree.deleteProject')}
            </button>
          </div>,
          document.body
        )}
    </>
  )
}

// ─── Reusable tree item ───────────────────────────────────────────────────
function TreeItem({
  icon: Icon,
  label,
  meta,
  active,
  onClick,
  onDelete,
  disabled,
  indent,
  showDelete = true,
  isPast = false,
  draft = false,
  state,
  sessionId,
  errorCount,
}: {
  icon?: typeof Bot
  label: string
  /** Secondary text after the label, e.g. the team of a session. */
  meta?: string
  active: boolean
  onClick: () => void
  onDelete?: (e: React.MouseEvent) => void
  disabled?: boolean
  indent: number
  showDelete?: boolean
  isPast?: boolean
  /** Client-side placeholder for a chat that has not been started yet. */
  draft?: boolean
  state?: string
  sessionId?: string
  errorCount?: number
}) {
  const pl = 28 + (indent - 1) * 16 // indent=1→28px, indent=2→44px
  const { t } = useTranslation()
  // Chat rows read their own run state so every call site shows it for free.
  const busy = useChatStore((s) => {
    if (!sessionId) return null
    if (s.streamingSessions[sessionId]) return 'working' as const
    if (s.delegatingSessions[sessionId]) return 'delegating' as const
    if (s.systemCommandSessions[sessionId]) return 'working' as const
    return null
  })
  return (
    <div className="group relative">
      <TooltipProvider>
        <Tooltip>
          <TooltipTrigger className="w-full text-left border-none bg-transparent p-0 block cursor-pointer">
            <div
              onClick={onClick}
              data-session-id={sessionId}
              style={{ paddingLeft: `${pl}px` }}
              className={`w-full flex items-center gap-2 pr-8 py-1.5 rounded-md text-xs leading-tight transition-all cursor-pointer ${
                active
                  ? 'bg-primary/10 text-primary dark:bg-primary/20 dark:text-primary-foreground shadow-xs font-semibold'
                  : draft
                    ? 'text-muted-foreground/70 hover:bg-muted/20 hover:text-foreground'
                    : 'text-muted-foreground hover:bg-muted/20 hover:text-foreground'
              } ${draft ? 'border border-dashed border-muted-foreground/25' : ''}`}
            >
              <div className="relative flex items-center justify-center shrink-0">
                {Icon && <Icon className="h-3.5 w-3.5 opacity-70" />}
                {state && (
                  <span
                    className={cn(
                      'absolute -bottom-0.5 -right-0.5 w-1.5 h-1.5 rounded-full border border-card',
                      state === 'processing'
                        ? 'bg-[var(--success)]'
                        : state === 'idle'
                          ? 'bg-amber-500'
                          : 'bg-muted-foreground/40'
                    )}
                  />
                )}
                {errorCount != null && errorCount > 0 && (
                  <span className="absolute -top-0.5 -right-0.5 w-1.5 h-1.5 rounded-full bg-[var(--destructive)] border border-card" />
                )}
              </div>
              <span className="truncate text-left flex-1 font-medium">
                {busy && (
                  <Loader2
                    role="status"
                    aria-label={t(
                      busy === 'delegating' ? 'sessionTree.delegating' : 'sessionTree.working'
                    )}
                    data-testid="session-busy"
                    className={cn(
                      'mr-1.5 -mt-px inline-block h-3 w-3 animate-spin align-middle',
                      busy === 'delegating' ? 'text-amber-500' : 'text-signal'
                    )}
                  />
                )}
                {label}
                {meta && (
                  <span className="ml-1.5 align-middle text-[10px] font-normal text-muted-foreground/60">
                    {meta}
                  </span>
                )}
                {draft && (
                  <span className="ml-1.5 align-middle inline-block px-1.5 py-px rounded text-[9px] font-medium bg-muted-foreground/10 text-muted-foreground/70">
                    {t('sessionTree.draftBadge')}
                  </span>
                )}
                {isPast && (
                  <span className="ml-1.5 align-middle inline-block px-1.5 py-px rounded text-[9px] font-medium bg-amber-500/10 text-amber-600/60">
                    Past
                  </span>
                )}
              </span>
            </div>
          </TooltipTrigger>
          <TooltipContent side="right" sideOffset={12} className="max-w-[280px] break-all z-50">
            {label}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
      {showDelete && onDelete && (
        <button
          onClick={onDelete}
          disabled={disabled}
          className="absolute right-1.5 top-1/2 -translate-y-1/2 p-0.5 rounded hover:bg-destructive/10 hover:text-destructive text-muted-foreground/30 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100 transition-all cursor-pointer disabled:opacity-0 z-10"
          title="Delete chat"
        >
          <Trash2 className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  )
}
