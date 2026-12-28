import { useTranslation } from '@/lib/i18n'
import { type KeyboardEvent, useRef, useEffect, useCallback, useState, useMemo } from 'react'
import { createPortal } from 'react-dom'
import { toast } from 'sonner'
import { ArrowUp, Plus, ChevronRight, Check, Palette } from 'lucide-react'
import { uploadFile, getProjectBranches } from '@/lib/api'
import type { HarnessRef, Project } from '@/types'
import { isDraftSessionId } from '@/stores/chatStore'
import type { SessionUsage, RewindFillDetail } from '@/types/chat'
import { cn, pathsMatch } from '@/lib/utils'
import { useRuntimeStore } from '@/stores/runtimeStore'
import { useChatStore } from '@/stores/chatStore'
import { useWorkspaceCapabilities } from '@/hooks/useWorkspaceCapabilities'
import { ChatInputAutocomplete, type ChatInputAutocompleteHandle } from './ChatInputAutocomplete'
import { isSlashCommandName, slashCommandName } from '@/lib/slashCommands'
import { EngineBadge } from './chat/EngineBadge'
import { ModelPicker, type ComposerTier } from './chat/ModelPicker'
import { CacheLossDialog } from './chat/CacheLossDialog'
import { NEEDS_CONFIRMATION } from '@/hooks/useSessionModel'
import { useSessionModel } from '@/hooks/useSessionModel'
import { ChatInputAttachments, type Attachment } from './ChatInputAttachments'
import { clearChatDraft, getChatDraft, setChatDraft } from './chat/chatDrafts'

export interface ChatInputProps {
  onSend: (
    text: string, 
    files?: { name: string; path: string }[],
    group?: string,
    projectPath?: string,
    selectedElement?: any
  ) => boolean | void | Promise<boolean | void>
  onCancel: () => void
  streaming: boolean
  delegating: boolean
  disabled: boolean
  activeSessionId?: string
  processing?: boolean

  // Redesign selectors props
  showL2Selectors?: boolean
  groups?: string[]
  projects?: Project[]
  groupsLoading?: boolean
  groupsError?: string | null
  onRetryGroups?: () => void
  selectedGroup?: string
  selectedProjectPath?: string
  onGroupChange?: (group: string) => void
  onProjectChange?: (path: string) => void
  readOnlySelectors?: boolean
  ctxwinUsed?: number
  ctxwinLimit?: number
  sessionUsage?: SessionUsage
  modelName?: string
  taskLevel?: string


  // Autocomplete: skill names fetched from /api/skills
  skillNames?: string[]
  // Refetches skill names when the "/" popup opens (hot reload after install)
  onRefreshSkills?: () => void

  // @ file completion: root directory (usually session project_path)
  atRootDir?: string

  // Selected preview element
  selectedTarget?: any
  onClearSelectedTarget?: () => void

  /** Local coding CLI the selected team uses for new chats. */
  teamHarness?: HarnessRef
}

/** Segment text budgets per width tier (ui-spec §2.5). */
const SEGMENT_WIDTH: Record<ComposerTier, { team: number; project: number; branch: number }> = {
  A: { team: 72, project: 112, branch: 88 },
  B: { team: 44, project: 64, branch: 52 },
  C: { team: 40, project: 0, branch: 64 },
}

/**
 * Branch names differ at the tail (`feature/composer-v2`), so keep the end and
 * hide the middle. The budget is per tier: A keeps 10 characters, B/C fewer.
 */
function midEllipsis(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text
  return `…${text.slice(-(maxChars - 1))}`
}

const BRANCH_BUDGET: Record<ComposerTier, number> = { A: 11, B: 5, C: 7 }

/** Card width drives the three collapse tiers; jsdom reports 0, so fall back. */
function useComposerWidth(ref: React.RefObject<HTMLDivElement | null>): number {
  const [width, setWidth] = useState(0)
  useEffect(() => {
    const measure = () => {
      const measured = ref.current?.getBoundingClientRect().width ?? 0
      setWidth(measured > 0 ? measured : window.innerWidth)
    }
    measure()
    window.addEventListener('resize', measure)
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure)
    if (observer && ref.current) observer.observe(ref.current)
    return () => {
      window.removeEventListener('resize', measure)
      observer?.disconnect()
    }
  }, [ref])
  return width
}

export function ChatInput({
  onSend,
  onCancel,
  streaming,
  delegating,
  disabled,
  activeSessionId,
  processing = false,
  showL2Selectors = false,
  groups = [],
  projects = [],
  groupsLoading = false,
  groupsError = null,
  onRetryGroups,
  selectedGroup = '',
  selectedProjectPath = '',
  onGroupChange,
  onProjectChange,
  readOnlySelectors = false,
  ctxwinUsed = 0,
  ctxwinLimit = 0,
  sessionUsage,
  skillNames = [],
  onRefreshSkills,
  atRootDir = '',
  selectedTarget,
  onClearSelectedTarget,
  taskLevel,
  teamHarness,
}: ChatInputProps) {
  const { t } = useTranslation()
  const sessionModel = useSessionModel(activeSessionId)
  const unstarted = !activeSessionId || isDraftSessionId(activeSessionId)
  const harness = sessionModel.state?.harness ?? (unstarted ? teamHarness : undefined)
  const draftKey = activeSessionId || '__new_chat__'
  const currentDraftKey = useRef(draftKey)
  currentDraftKey.current = draftKey
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const cardRef = useRef<HTMLDivElement>(null)
  const groupRef = useRef<HTMLDivElement>(null)
  const projectRef = useRef<HTMLDivElement>(null)
  const branchRef = useRef<HTMLDivElement>(null)
  const cwRef = useRef<HTMLButtonElement>(null)
  const [attachments, setAttachments] = useState<Attachment[]>([])
  const composerWidth = useComposerWidth(cardRef)
  const tier: ComposerTier = composerWidth >= 640 ? 'A' : composerWidth >= 420 ? 'B' : 'C'
  const isDesignMode = useRuntimeStore((s) => s.isDesignMode)
  const setDesignMode = useRuntimeStore((s) => s.setDesignMode)
  const setSidebarCollapsed = useRuntimeStore((s) => s.setSidebarCollapsed)
  const { canUseDesignMode } = useWorkspaceCapabilities()

  // ─── Autocomplete ref (access handleInput / handleKeyDown) ───────────────
  const acRef = useRef<ChatInputAutocompleteHandle>(null)

  // ─── Inline highlight (backdrop-textarea) state ───────────────────────────
  const backdropInnerRef = useRef<HTMLDivElement>(null)
  const [inputValue, setInputValue] = useState(() => getChatDraft(draftKey).text)
  // Maps display label (e.g. "src/ChatInput.tsx") → absolute path
  const [atMentions, setAtMentions] = useState<Map<string, string>>(() => getChatDraft(draftKey).mentions)
  const mentionsRef = useRef(atMentions)

  useEffect(() => {
    const draft = getChatDraft(draftKey)
    mentionsRef.current = draft.mentions
    // Restore the external session draft together with the uncontrolled textarea.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setAtMentions(draft.mentions)
    setInputValue(draft.text)
    if (inputRef.current) {
      inputRef.current.value = draft.text
      autoResize()
    }
  }, [draftKey])

  // Selectors State
  const [activeDropdown, setActiveDropdown] = useState<'group' | 'project' | 'branch' | null>(null)
  const [dropdownPos, setDropdownPos] = useState<{ top?: number; bottom?: number; left: number } | null>(null)
  const [branch, setBranch] = useState<string>('main')
  const [branches, setBranches] = useState<string[]>(['main'])
  const branchRequestRef = useRef(0)
  const [cwOpen, setCwOpen] = useState(false)
  const [cwPos, setCwPos] = useState<{ bottom: number; left: number } | null>(null)

  // Sets for O(1) token-type lookup (used by backdrop highlight)
  const commandSet = useMemo(() => ({ has: (word: string) => isSlashCommandName(word) }), [])
  const skillSet   = useMemo(() => new Set(skillNames), [skillNames])

  // Build highlighted HTML for backdrop rendering
  const highlightedHtml = useMemo(() => {
    if (!inputValue) return ''
    // 1. HTML escape
    let result = inputValue
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')

    // 2. Extract @mention tokens FIRST (placeholder), so slash regex won't
    //    accidentally match path segments like /components in @src/components/
    const mentionMap: string[] = []
    result = result.replace(/(^|\s)(@\S+)/g, (_m, pre, mention) => {
      const idx = mentionMap.length
      mentionMap.push(mention) // includes @
      return `${pre}\uE000${idx}\uE000`
    })

    // 3. Highlight /command or /skill tokens (safe: @ paths already removed)
    result = result.replace(/(^|\s)(\/[a-z][a-z0-9-]*)/gi, (_m, pre, cmd) => {
      const word = cmd.slice(1).toLowerCase()
      if (commandSet.has(word)) {
        return `${pre}<span class="text-primary bg-primary/15">${cmd}</span>`
      } else if (skillSet.has(word)) {
        return `${pre}<span class="text-success bg-success/15">${cmd}</span>`
      }
      return `${pre}${cmd}`
    })

    // 4. Restore @mentions, highlighting resolved ones in sky-blue
    result = result.replace(/\uE000(\d+)\uE000/g, (_m, idxStr) => {
      const mention = mentionMap[Number(idxStr)] // includes @
      const label   = mention.slice(1)
      if (atMentions.has(label)) {
        return `<span class="text-sky-600 bg-sky-500/15 dark:text-sky-400">${mention}</span>`
      }
      return mention
    })

    // 5. Newlines → <br>, trailing nbsp preserves last-line height
    return result.replace(/\n/g, '<br>') + '\u00a0'
  }, [inputValue, commandSet, skillSet, atMentions])

  // Backdrop is needed when any token would be highlighted
  const hasHighlight = useMemo(() => {
    // Check for /command or /skill pattern
    if (/(^|\s)\/[a-z]/i.test(inputValue)) {
      const tokens = inputValue.match(/(?:^|\s)(\/[a-z][a-z0-9-]*)/gi) || []
      if (tokens.some(t => {
        const w = t.trim().slice(1).toLowerCase()
        return commandSet.has(w) || skillSet.has(w)
      })) return true
    }
    // Check for resolved @mentions
    return Array.from(atMentions.keys()).some(label => inputValue.includes(`@${label}`))
  }, [inputValue, commandSet, skillSet, atMentions])

  function autoResize() {
    const el = inputRef.current
    if (!el) return
    el.style.height = 'auto'
    const nextHeight = Math.min(Math.max(el.scrollHeight, 34.4), 160)
    el.style.height = nextHeight + 'px'
  }

  // ─── Callbacks for autocomplete component ────────────────────────────────

  // Called by autocomplete after it modifies textarea content (e.g. applying a selection)
  const handleAutocompleteValueChange = useCallback(() => {
    const el = inputRef.current
    if (!el) return
    autoResize()
    setInputValue(el.value)
    setChatDraft(draftKey, { text: el.value, mentions: mentionsRef.current })
  }, [draftKey])

  // Called by autocomplete when a file @mention is resolved
  const handleSelectMention = useCallback((path: string, name: string) => {
    const mentions = new Map(mentionsRef.current).set(name, path)
    mentionsRef.current = mentions
    setAtMentions(mentions)
    setChatDraft(draftKey, { text: inputRef.current?.value || '', mentions })
  }, [draftKey])

  // Context window ring calculation
  const cwPct = useMemo(() => {
    if (!ctxwinLimit || ctxwinLimit <= 0) return 0
    return Math.min(100, Math.max(0, (ctxwinUsed / ctxwinLimit) * 100))
  }, [ctxwinUsed, ctxwinLimit])
  const cwRadius = 7
  const cwCircum = 2 * Math.PI * cwRadius
  const cwOffset = cwCircum - (cwPct / 100) * cwCircum
  const currentUsageSegment = sessionUsage?.segments?.find(segment => segment.index === sessionUsage.current_segment)?.totals
  const cacheRate = (hit: number, input: number) => input > 0 ? `${((hit / input) * 100).toFixed(1)}%` : 'unknown'

  // Compute fixed position for dropdown menus (must break out of overflow-x-auto clipping)
  const computeDropdownPos = useCallback((dropdown = activeDropdown) => {
    if (!dropdown) return null
    const ref = dropdown === 'group' ? groupRef
              : dropdown === 'project' ? projectRef
              : branchRef
    const rect = ref.current?.getBoundingClientRect()
    if (!rect) return null

    const dropdownWidth = 240
    const margin = 4
    const vw = window.innerWidth
    const vh = window.innerHeight
    const estimatedHeight = 240

    let left = rect.left
    if (left + dropdownWidth > vw - 8) left = vw - dropdownWidth - 8
    if (left < 8) left = 8

    if (rect.bottom + margin + estimatedHeight > vh) {
      return { top: undefined, bottom: vh - rect.top + margin, left }
    }
    return { top: rect.bottom + margin, bottom: undefined, left }
  }, [activeDropdown])

  useEffect(() => {
    if (!activeDropdown) return
    const update = () => setDropdownPos(computeDropdownPos())
    window.addEventListener('resize', update)
    window.addEventListener('scroll', update, true)
    return () => {
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', update, true)
    }
  }, [activeDropdown, computeDropdownPos])

  // Close dropdown when clicking outside. The dropdown menus are portaled
  // to document.body (see createPortal below), so they are NOT descendants
  // of groupRef/projectRef/branchRef. We also check for the closest
  // [data-dropdown-portal] ancestor so clicks on menu options don't close
  // the menu before their onClick fires (which would happen if we only
  // checked the button wrapper refs).
  useEffect(() => {
    function handleClickOutside(e: MouseEvent) {
      const targets = [groupRef.current, projectRef.current, branchRef.current]
      const clickedInside = targets.some((ref) => ref && ref.contains(e.target as Node))
      if (clickedInside) return
      const clickedInPortal = (e.target as HTMLElement)?.closest?.('[data-dropdown-portal]')
      if (clickedInPortal) return
      const clickedRing = cwRef.current?.contains(e.target as Node)
      setCwOpen((prev) => (prev && !clickedRing ? false : prev))
      setActiveDropdown(null)
    }
    document.addEventListener('mousedown', handleClickOutside)
    return () => document.removeEventListener('mousedown', handleClickOutside)
  }, [])

  // Fetch branches dynamically based on the selected project path
  useEffect(() => {
    const requestId = ++branchRequestRef.current
    let cancelled = false
    let pending = false
    const polling = readOnlySelectors && !!activeSessionId
    const isCurrent = () => !cancelled && branchRequestRef.current === requestId
    const updateBranches = async () => {
      if (!isCurrent() || pending || (polling && document.hidden)) return
      if (selectedProjectPath && projects.length > 0) {
        const proj = projects.find((p) => pathsMatch(p.path, selectedProjectPath))
        if (proj) {
          pending = true
          try {
            const list = await getProjectBranches(proj.id)
            if (!isCurrent()) return
            setBranches(list)
            if (list.length > 0) {
              setBranch(prev => !readOnlySelectors && list.includes(prev) ? prev : list[0])
            }
          } catch {
            if (!isCurrent()) return
            setBranches(prev => (prev.length === 1 && prev[0] === 'main') ? prev : ['main'])
          } finally { pending = false }
          return
        }
      }
      if (!isCurrent()) return
      setBranches(prev => (prev.length === 1 && prev[0] === 'main') ? prev : ['main'])
    }
    let timer: ReturnType<typeof setInterval> | undefined
    const refresh = () => {
      clearInterval(timer)
      void updateBranches()
      if (polling && !document.hidden) timer = setInterval(() => { void updateBranches() }, 10000)
    }
    refresh()
    if (polling) document.addEventListener('visibilitychange', refresh)
    return () => {
      cancelled = true
      clearInterval(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [selectedProjectPath, projects, activeSessionId, readOnlySelectors])

  // Teams are not bound to projects: every team can work in every project.
  const filteredProjects = projects

  // An empty path represents the agent's local default workspace. Preserve it
  // instead of forcing every new session onto the first configured project.
  useEffect(() => {
    if (showL2Selectors && selectedGroup && onProjectChange) {
      const activeProj = filteredProjects.find(p => pathsMatch(p.path, selectedProjectPath))
      if (selectedProjectPath && !activeProj) {
        onProjectChange('')
      }
    }
  }, [selectedGroup, filteredProjects, selectedProjectPath, onProjectChange, showL2Selectors])

  useEffect(() => {
    if (!streaming) {
      inputRef.current?.focus()
    }
  }, [streaming])

  useEffect(() => {
    // A rewind fills the composer with the message being edited: its text and
    // the attachments it was sent with, so images are not silently dropped.
    const handleFill = (e: Event) => {
      const detail = (e as CustomEvent<RewindFillDetail | undefined>).detail;
      const text = detail?.text || '';
      const restored: Attachment[] = (detail?.files || []).map((file, index) => ({
        id: `rewind-${index}-${file.path}`,
        name: file.name,
        // The file already exists on disk, so the server serves the preview.
        previewUrl: `/api/files/content?path=${encodeURIComponent(file.path)}`,
        status: 'done',
        path: file.path,
      }));
      setAttachments((prev) => {
        prev.forEach((att) => URL.revokeObjectURL(att.previewUrl));
        return restored;
      });
      if (inputRef.current) {
        inputRef.current.value = text;
        setInputValue(text);
        setChatDraft(draftKey, { text, mentions: mentionsRef.current });
        autoResize();
        inputRef.current.focus();
      }
    };
    window.addEventListener('fill-chat-input', handleFill);
    return () => window.removeEventListener('fill-chat-input', handleFill);
  }, [draftKey]);

  // Cleanup object URLs on unmount
  const attachmentsRef = useRef<Attachment[]>([])
  useEffect(() => {
    attachmentsRef.current = attachments
  }, [attachments])

  useEffect(() => {
    return () => {
      attachmentsRef.current.forEach((att) => {
        URL.revokeObjectURL(att.previewUrl)
      })
    }
  }, [])

  const uploadImageFiles = useCallback((files: File[]) => {
    for (const file of files) {
      if (!file.type.startsWith('image/')) continue

      const id = Math.random().toString(36).substring(2, 9)
      const previewUrl = URL.createObjectURL(file)

      const newAttachment: Attachment = {
        id,
        file,
        name: file.name || `image-${Date.now()}.png`,
        previewUrl,
        status: 'uploading',
      }

      setAttachments((prev) => [...prev, newAttachment])

      uploadFile(file, activeSessionId)
        .then((res) => {
          setAttachments((prev) =>
            prev.map((att) => (att.id === id ? { ...att, status: 'done', path: res.path } : att))
          )
        })
        .catch((err) => {
          console.error('Failed to upload image:', err)
          toast.error(t('common.failedToUploadImage'))
          setAttachments((prev) =>
            prev.map((att) =>
              att.id === id
                ? { ...att, status: 'failed', error: err.message || 'Upload failed' }
                : att
            )
          )
        })
    }
  }, [activeSessionId, t])

  const handlePaste = useCallback(
    (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
      const filesToUpload: File[] = []
      for (const item of e.clipboardData.items) {
        if (!item.type.startsWith('image/')) continue
        const file = item.getAsFile()
        if (file) filesToUpload.push(file)
      }

      if (filesToUpload.length === 0) return

      // Prevent pasting raw image content into textarea text
      e.preventDefault()
      uploadImageFiles(filesToUpload)
    },
    [uploadImageFiles]
  )

  const handleFileChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    uploadImageFiles(Array.from(e.target.files || []))
    // Allow selecting the same file again after removing it or an upload failure.
    e.target.value = ''
  }, [uploadImageFiles])

  const handleDragOver = useCallback((e: React.DragEvent<HTMLDivElement>) => {
    if (Array.from(e.dataTransfer.types).includes('Files')) {
      e.preventDefault()
      e.dataTransfer.dropEffect = 'copy'
    }
  }, [])

  const handleDrop = useCallback((e: React.DragEvent<HTMLDivElement>) => {
    if (!Array.from(e.dataTransfer.types).includes('Files')) return
    e.preventDefault()
    uploadImageFiles(Array.from(e.dataTransfer.files || []))
  }, [uploadImageFiles])

  const removeAttachment = useCallback((id: string) => {
    setAttachments((prev) => {
      const target = prev.find((att) => att.id === id)
      if (target) {
        URL.revokeObjectURL(target.previewUrl)
      }
      return prev.filter((att) => att.id !== id)
    })
  }, [])

  const handleSubmit = useCallback(async () => {
    const draftText = inputRef.current?.value || ''
    const rawText = draftText.trim()

    // Block sending if there are uploads in progress
    const hasUploading = attachments.some((att) => att.status === 'uploading')
    if (hasUploading) return

    const uploadedFiles = attachments
      .filter((att) => att.status === 'done' && att.path)
      .map((att) => ({ name: att.name, path: att.path! }))

    if ((!rawText && uploadedFiles.length === 0) || disabled) return

    // A new L2 conversation needs a concrete team. Keep the draft intact
    // while team data is still loading or unavailable.
    if (showL2Selectors && !activeSessionId) {
      if (groupsLoading) {
        toast.info(t('chat.teamLoading'))
        return
      }
      if (groupsError) {
        toast.error(groupsError)
        return
      }
      if (!selectedGroup) {
        toast.error(t('chat.teamRequired'))
        return
      }
    }

    // Management commands mutate session state and must not be queued behind
    // an active request. Ordinary text follows the session's queue semantics.
    // /cancel is still sent while streaming: the backend lists the running
    // work, and /cancel <n> or /cancel all stops it.
    const command = attachments.length === 0 ? slashCommandName(rawText) : null
    if ((streaming || processing) && (command === 'clear' || command === 'compact')) {
      return
    }

    // Replace @displayLabel → absolute path before sending to LLM
    let text = rawText
    atMentions.forEach((absPath, label) => {
      text = text.split(`@${label}`).join(absPath)
    })

    // Fallback prompt to satisfy backend non-empty check
    const finalPrompt =
      text ||
      (uploadedFiles.length === 1 ? `Pasted image: ${uploadedFiles[0].name}` : 'Pasted images')

    const selectedElement = selectedTarget ? {
      file_path: selectedTarget.filePath,
      selector: selectedTarget.selector,
      text: selectedTarget.text,
      html_hint: selectedTarget.htmlHint
    } : undefined

    // Clear before awaiting. Sending the first message of an empty transcript
    // remounts the composer, and a remount restores whatever the draft still
    // holds — which left the accepted text sitting in the box.
    const draftMentions = mentionsRef.current
    clearChatDraft(draftKey)
    if (inputRef.current) {
      inputRef.current.value = ''
      inputRef.current.style.height = 'auto'
    }
    setInputValue('')

    const accepted = await onSend(
      finalPrompt,
      uploadedFiles.length > 0 ? uploadedFiles : undefined,
      selectedGroup || undefined,
      selectedProjectPath || undefined,
      selectedElement
    )

    // Nothing was sent: hand the text back unless the user already moved on.
    if (accepted === false) {
      if (currentDraftKey.current === draftKey) {
        setChatDraft(draftKey, { text: draftText, mentions: draftMentions })
        mentionsRef.current = draftMentions
        setAtMentions(draftMentions)
        if (inputRef.current) {
          inputRef.current.value = draftText
          setInputValue(draftText)
          autoResize()
        }
      }
      return
    }

    if (currentDraftKey.current !== draftKey) return
    mentionsRef.current = new Map()
    setAtMentions(new Map())

    // Clear and revoke attachments
    attachments.forEach((att) => URL.revokeObjectURL(att.previewUrl))
    setAttachments([])
  }, [activeSessionId, disabled, draftKey, groupsError, groupsLoading, onSend, processing, selectedGroup, selectedProjectPath, selectedTarget, showL2Selectors, streaming, t, attachments, atMentions])

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return

    // Delegate autocomplete keyboard navigation first
    if (acRef.current?.handleKeyDown(e)) return

    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      handleSubmit()
    }
  }

  // Sync backdrop scroll with textarea scroll
  const handleScroll = useCallback(() => {
    if (backdropInnerRef.current && inputRef.current) {
      backdropInnerRef.current.style.marginTop = `-${inputRef.current.scrollTop}px`
    }
  }, [])

  // Update input state and delegate autocomplete detection on every input change
  const handleInput = useCallback(() => {
    autoResize()
    const el = inputRef.current
    if (!el) return
    setInputValue(el.value)
    setChatDraft(draftKey, { text: el.value, mentions: mentionsRef.current })
    acRef.current?.handleInput()
  }, [draftKey])

  const toggleDropdown = useCallback((next: 'group' | 'project' | 'branch') => {
    if (readOnlySelectors) return
    const target = activeDropdown === next ? null : next
    setDropdownPos(target ? computeDropdownPos(target) : null)
    setActiveDropdown(target)
  }, [activeDropdown, computeDropdownPos, readOnlySelectors])

  // Esc unwinds one layer at a time: an open selector menu first, then focus
  // back to the textarea without touching the caret.
  const handleMetaKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'Escape') return
    if (activeDropdown) {
      e.preventDefault()
      setActiveDropdown(null)
      return
    }
    e.preventDefault()
    inputRef.current?.focus()
  }

  // Segments open their menu with Enter/Space (native click) or either arrow.
  const openSegments = (next: 'group' | 'project' | 'branch') => (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    e.preventDefault()
    if (!activeDropdown) toggleDropdown(next)
  }

  const toggleRing = () => {
    if (cwOpen) {
      setCwOpen(false)
      return
    }
    const rect = cwRef.current?.getBoundingClientRect()
    if (!rect) return
    const left = Math.min(Math.max(12, rect.left - 116), Math.max(12, window.innerWidth - 232 - 12))
    setCwPos({ bottom: window.innerHeight - rect.top + 8, left })
    setCwOpen(true)
    // Usage totals arrive with the session list, which otherwise refreshes
    // only on window focus; fetch it now so the popover shows this turn.
    if (sessionUsage) void useChatStore.getState().loadSessions()
  }

  const segWidth = SEGMENT_WIDTH[tier]
  const showBranch = filteredProjects.length > 0 && !!selectedProjectPath
  const showProject = tier !== 'C'
  const groupLabel = selectedGroup || 'Select Group'
  const selectedProject = projects.find((p) => pathsMatch(p.path, selectedProjectPath))
  const projectLabel = selectedProjectPath
    ? (selectedProject?.name || t('chat.local'))
    : (filteredProjects.length === 0 ? t('chat.composerNoProject') : t('chat.local'))
  const canPick = !readOnlySelectors
  const segmentClass = (interactive: boolean) => cn(
    `group/seg relative flex h-5 items-center gap-1 rounded-[4px] px-1 text-[12px] font-medium leading-none text-[#C2C3C7] transition-colors after:absolute after:inset-x-[-2px] after:top-0 after:bottom-[-4px] after:content-['']`,
    interactive
      ? 'cursor-pointer hover:bg-white/[0.04] hover:text-[#EDEDF0] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF]'
      : 'cursor-default',
  )
  const segmentChevron = tier === 'C' ? null : (
    <ChevronRight
      aria-hidden="true"
      className="h-2.5 w-2.5 shrink-0 opacity-0 transition-opacity group-hover/seg:opacity-60 group-focus-visible/seg:opacity-60"
    />
  )
  const identityStatus = groupsLoading
    ? t('chat.teamLoading')
    : groups.length === 0
      ? t('chat.noTeams')
      : null

  return (
    <div className="w-full py-2">
      {/* Input card: the only three things that belong here are the textarea,
          the attach button and the send/stop button. */}
      <div
        ref={cardRef}
        className={cn(
          'relative flex flex-col rounded-xl bg-card p-[10px] transition-shadow',
          'shadow-[inset_0_0_0_1px_rgba(255,255,255,0.06),0_1px_2px_rgba(0,0,0,0.28)]',
          'focus-within:shadow-[inset_0_0_0_1px_rgba(138,180,255,0.55),0_0_0_3px_rgba(138,180,255,0.14)]',
          disabled && 'opacity-[0.55]',
        )}
        onDragOver={handleDragOver}
        onDrop={handleDrop}
      >
          {/* Attachments preview & Selected Element Badge */}
          <ChatInputAttachments
            attachments={attachments}
            selectedTarget={selectedTarget}
            onClearSelectedTarget={onClearSelectedTarget}
            onRemove={removeAttachment}
          />

          {/* Scoped CSS to create macOS-style inset overlay scrollbars */}
          <style>{`
            .hig-menu-scroll::-webkit-scrollbar {
              width: 8px;
              height: 8px;
            }
            .hig-menu-scroll::-webkit-scrollbar-track {
              background: transparent;
            }
            .hig-menu-scroll::-webkit-scrollbar-thumb {
              background-color: rgba(120, 120, 128, 0.25);
              border-radius: 9999px;
              border: 2px solid transparent;
              background-clip: padding-box;
            }
            .hig-menu-scroll::-webkit-scrollbar-thumb:hover {
              background-color: rgba(120, 120, 128, 0.45);
            }
          `}</style>

          {/* ── Textarea with backdrop highlight layer & absolute popups ── */}
          <div className="relative w-full">
            {/* ── Autocomplete popups (/ commands + @ files) ── */}
            <ChatInputAutocomplete
              ref={acRef}
              value={inputValue}
              inputRef={inputRef}
              skillNames={skillNames}
              atRootDir={atRootDir}
              onSelectMention={handleSelectMention}
              onValueChange={handleAutocompleteValueChange}
              onRefreshSkills={onRefreshSkills}
            />

            {/* Backdrop: renders highlighted tokens behind transparent textarea.
                Font size and layout MUST exactly match the textarea to keep text aligned,
                which both match the 14px / 1.6 font size of the chat area. */}
            {hasHighlight && (
              <div
                aria-hidden="true"
                className="absolute inset-0 pointer-events-none overflow-hidden select-none"
                style={{
                  paddingTop: '6px',
                  paddingBottom: '6px',
                  paddingLeft: '12px',
                  paddingRight: '12px',
                  border: '1px solid transparent',
                  margin: '0',
                  fontSize: '14px',
                  lineHeight: '1.6',
                  fontFamily: 'ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, "Noto Sans", sans-serif',
                  fontWeight: '400',
                  letterSpacing: 'normal',
                  wordSpacing: 'normal',
                  color: 'var(--foreground)',
                }}
              >
                <div
                  ref={backdropInnerRef}
                  className="whitespace-pre-wrap break-words"
                  dangerouslySetInnerHTML={{ __html: highlightedHtml }}
                />
              </div>
            )}
            <textarea
              ref={inputRef}
              className={cn(
                'w-full resize-none bg-transparent placeholder:text-muted-foreground focus:outline-none overflow-y-auto relative',
                hasHighlight ? '' : 'text-foreground'
              )}
              style={{
                paddingTop: '6px',
                paddingBottom: '6px',
                paddingLeft: '12px',
                paddingRight: '12px',
                border: '1px solid transparent',
                margin: '0',
                fontSize: '14px',
                lineHeight: '1.6',
                fontFamily: 'ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, "Noto Sans", sans-serif',
                fontWeight: '400',
                letterSpacing: 'normal',
                wordSpacing: 'normal',
                color: hasHighlight ? 'transparent' : 'var(--foreground)',
                caretColor: 'var(--foreground)',
                scrollbarWidth: 'none',
                minHeight: '34.4px',
                maxHeight: '160px',
              }}
              placeholder={disabled ? "" : "Ask anything..."}
              rows={1}
              disabled={disabled}
              onKeyDown={handleKeyDown}
              onInput={handleInput}
              onScroll={handleScroll}
              onPaste={handlePaste}
            />
          </div>

          {/* Action row: attach (+ / design mode) on the left, send/stop on the right. */}
          <div className="mt-1 flex h-8 items-center justify-between">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => fileInputRef.current?.click()}
                className="flex h-8 w-8 items-center justify-center rounded-lg text-[#9CA3AF] transition-colors hover:bg-white/[0.06] hover:text-[#EDEDF0] active:bg-white/[0.10] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF] cursor-pointer"
                title="Add context"
              >
                <Plus className="h-4 w-4 stroke-2" />
              </button>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/*"
                multiple
                onChange={handleFileChange}
                className="hidden"
                tabIndex={-1}
                aria-hidden="true"
              />
              {activeSessionId !== 'l1' && canUseDesignMode && (
              <button
                type="button"
                onClick={() => {
                  const nextMode = !isDesignMode
                  setDesignMode(nextMode)
                  setSidebarCollapsed(nextMode)
                }}
                className={cn(
                  "flex h-8 w-8 items-center justify-center rounded-lg transition-colors cursor-pointer focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF]",
                  isDesignMode
                    ? "bg-primary/20 text-primary"
                    : "text-[#9CA3AF] hover:bg-white/[0.06] hover:text-[#EDEDF0]"
                )}
                title="Design Mode"
              >
                <Palette className="h-4 w-4 stroke-2" />
              </button>
              )}
            </div>

            <div className="flex items-center gap-1">
              {(streaming || delegating || processing) && (
                <button
                  type="button"
                  onClick={onCancel}
                  aria-label={t('common.stopped')}
                  className="flex h-8 w-8 items-center justify-center rounded-lg bg-[rgba(248,113,113,0.12)] transition-colors hover:bg-[rgba(248,113,113,0.2)] cursor-pointer focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF]"
                >
                  <span aria-hidden="true" className="h-3 w-3 rounded-[2px] bg-[#F87171]" />
                </button>
              )}
              {(!(streaming || delegating || processing) || !!inputValue.trim()) && (
                <button
                  type="button"
                  aria-label={t('chat.sendMessage')}
                  onClick={handleSubmit}
                  disabled={disabled || attachments.some((att) => att.status === 'uploading')}
                  className="flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-foreground transition-colors hover:bg-[#2E6BEE] active:bg-[#1E56D0] disabled:bg-[rgba(255,255,255,0.06)] disabled:text-[rgba(255,255,255,0.6)] disabled:cursor-not-allowed cursor-pointer focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF]"
                >
                  <ArrowUp className="h-4 w-4 stroke-[2.5]" />
                </button>
              )}
            </div>
          </div>
      </div>

      {/* Meta row: no surface of its own, one 24px line, never wraps. */}
      <div
        data-testid="composer-meta"
        className="mt-2 flex h-6 items-center justify-between gap-3 px-[10px]"
        onKeyDown={handleMetaKeyDown}
      >
        {/* Identity group: who is answering, in which workspace, on which branch. */}
        <div className="flex min-w-0 items-center" style={{ maxWidth: '50%' }}>
          {!showL2Selectors ? null : groupsError ? (
            <span className="flex min-w-0 items-center gap-1 text-[11px] leading-none text-destructive">
              <span className="truncate">{t('chat.teamLoadFailed')}</span>
              {onRetryGroups && (
                <button type="button" className="shrink-0 underline underline-offset-2 cursor-pointer" onClick={onRetryGroups}>
                  {t('chat.retry')}
                </button>
              )}
            </span>
          ) : identityStatus ? (
            <span className="truncate text-[11px] leading-none text-[#9CA3AF]">{identityStatus}</span>
          ) : (
            <>
              <div ref={groupRef} className="min-w-0">
                <button
                  type="button"
                  onClick={() => toggleDropdown('group')}
                  onKeyDown={openSegments('group')}
                  aria-haspopup="menu"
                  aria-expanded={activeDropdown === 'group'}
                  title={readOnlySelectors ? t('chat.contextLocked') : groupLabel}
                  className={segmentClass(canPick)}
                >
                  <span className="truncate" style={{ maxWidth: `${segWidth.team}px` }}>
                    {groupLabel}
                  </span>
                  {segmentChevron}
                </button>
              </div>

              {showProject && selectedGroup && (
                <>
                  <ChevronRight aria-hidden="true" className="mx-0.5 h-2.5 w-2.5 shrink-0 text-[rgba(156,163,175,0.5)]" />
                  <div ref={projectRef} className="min-w-0">
                    <button
                      type="button"
                      onClick={() => toggleDropdown('project')}
                      onKeyDown={openSegments('project')}
                      aria-haspopup="menu"
                      aria-expanded={activeDropdown === 'project'}
                      title={readOnlySelectors ? t('chat.contextLocked') : projectLabel}
                      className={segmentClass(canPick)}
                    >
                      <span className="truncate" style={{ maxWidth: `${segWidth.project}px` }}>
                        {projectLabel}
                      </span>
                      {segmentChevron}
                    </button>
                  </div>
                </>
              )}

              {showBranch && (
                <>
                  <ChevronRight aria-hidden="true" className="mx-0.5 h-2.5 w-2.5 shrink-0 text-[rgba(156,163,175,0.5)]" />
                  <div ref={branchRef} className="min-w-0">
                    <button
                      type="button"
                      onClick={() => toggleDropdown('branch')}
                      onKeyDown={openSegments('branch')}
                      aria-haspopup="menu"
                      aria-expanded={activeDropdown === 'branch'}
                      title={branch}
                      className={segmentClass(canPick)}
                    >
                      <span className="truncate" style={{ maxWidth: `${segWidth.branch}px` }}>
                        {midEllipsis(branch, BRANCH_BUDGET[tier])}
                      </span>
                      {segmentChevron}
                    </button>
                  </div>
                </>
              )}
            </>
          )}
        </div>

        {/* Engine group: task type, engine (model + effort), context ring. */}
        <div className="flex min-w-0 shrink-0 items-center">
          {taskLevel ? (
            <>
              <span
                className="shrink-0 text-[10px] font-semibold uppercase leading-[14px] tracking-[0.06em] text-[#8C939E]"
                title={taskLevel}
              >
                {taskLevel}
              </span>
              <span aria-hidden="true" className="mx-1.5 shrink-0 text-[11px] leading-none text-[rgba(156,163,175,0.4)]">·</span>
            </>
          ) : null}

          {harness ? <EngineBadge key={activeSessionId || harness.id} harness={harness} tier={tier}
            session={unstarted ? undefined : activeSessionId} disabled={streaming || sessionModel.saving}
            error={sessionModel.error} onChange={(next) => void sessionModel.select({ provider_id: '', model_id: '', harness: next })} /> : <ModelPicker
            state={sessionModel.state}
            saving={sessionModel.saving}
            tier={tier}
            // A composer without a session still chooses the model of the chat
            // it is about to create, so only a disabled composer blocks it.
            disabled={disabled}
            onSelect={async (selection) => {
              const next = await sessionModel.select(selection)
              // A held-back switch is neither a failure nor applied yet: the
              // cache-loss dialog owns the next step, so report nothing.
              if (next === NEEDS_CONFIRMATION) return undefined
              return !!next
            }}
          />}
          <CacheLossDialog
            cache={sessionModel.pendingCacheLoss?.cache ?? null}
            busy={sessionModel.saving}
            onSwitch={() => void sessionModel.confirmCacheLoss()}
            onCompactAndSwitch={() => void sessionModel.confirmCacheLoss({ compact: true })}
            onCancel={sessionModel.dismissCacheLoss}
          />

          {ctxwinLimit > 0 && (
            <>
              <span aria-hidden="true" className="mx-1.5 shrink-0 text-[11px] leading-none text-[rgba(156,163,175,0.4)]">·</span>
              <button
                ref={cwRef}
                type="button"
                onClick={toggleRing}
                onKeyDown={(e) => {
                  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
                  e.preventDefault()
                  if (!cwOpen) toggleRing()
                }}
                aria-haspopup="dialog"
                aria-expanded={cwOpen}
                aria-label={`${Math.round(cwPct)}% context window`}
                className="group/ring relative flex h-5 items-center gap-1 rounded-[4px] px-1 transition-colors cursor-pointer hover:bg-white/[0.04] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#8AB4FF] after:absolute after:inset-x-[-2px] after:top-0 after:bottom-[-4px] after:content-['']"
              >
                <svg width="20" height="20" viewBox="0 0 20 20" className="shrink-0 -rotate-90" aria-hidden="true">
                  {/* Background track */}
                  <circle
                    cx="10" cy="10" r={cwRadius}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    className="text-[rgba(156,163,175,0.2)]"
                  />
                  {/* Progress arc */}
                  <circle
                    cx="10" cy="10" r={cwRadius}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinecap="round"
                    strokeDasharray={cwCircum}
                    strokeDashoffset={cwOffset}
                    className="text-signal transition-all duration-500 ease-out"
                  />
                </svg>
                {tier === 'A' && (
                  <span className="shrink-0 text-[11px] leading-none tabular-nums text-[#9CA3AF]" style={{ maxWidth: '32px' }}>
                    {Math.round(cwPct)}%
                  </span>
                )}
              </button>
            </>
          )}
        </div>
      </div>

      {/* Selector menus are portaled: the meta row has no overflow and must not
          clip them, and their width is independent of the segment width. */}
      {activeDropdown === 'group' && groups.length > 0 && createPortal(
        <div
          data-dropdown-portal
          className="fixed z-50 w-60 rounded-xl border border-border bg-popover p-1 shadow-lg max-h-60 overflow-y-auto"
          style={dropdownPos ? { top: dropdownPos.top !== undefined ? `${dropdownPos.top}px` : undefined, bottom: dropdownPos.bottom !== undefined ? `${dropdownPos.bottom}px` : undefined, left: `${dropdownPos.left}px` } : undefined}
        >
          {groups.map((g) => (
            <button
              key={g}
              type="button"
              onClick={() => {
                if (onGroupChange) onGroupChange(g)
                setActiveDropdown(null)
              }}
              className="flex w-full items-center justify-between px-2 py-1.5 text-left text-xs font-semibold rounded-lg hover:bg-muted text-foreground transition-colors"
            >
              <span>{g}</span>
              {selectedGroup === g && <Check className="h-3 w-3 text-primary" />}
            </button>
          ))}
        </div>,
        document.body
      )}

      {activeDropdown === 'project' && createPortal(
        <div
          data-dropdown-portal
          className="fixed z-50 w-60 rounded-xl border border-border bg-popover p-1 shadow-lg max-h-60 overflow-y-auto"
          style={dropdownPos ? { top: dropdownPos.top !== undefined ? `${dropdownPos.top}px` : undefined, bottom: dropdownPos.bottom !== undefined ? `${dropdownPos.bottom}px` : undefined, left: `${dropdownPos.left}px` } : undefined}
        >
          <button
            type="button"
            onClick={() => {
              if (onProjectChange) onProjectChange('')
              setActiveDropdown(null)
            }}
            className="flex w-full items-center justify-between px-2 py-1.5 text-left text-xs font-semibold rounded-lg hover:bg-muted text-foreground transition-colors"
          >
            <span className="truncate">{t('chat.local')}</span>
            {!selectedProjectPath && <Check className="h-3 w-3 text-primary" />}
          </button>
          {filteredProjects.map((p) => (
            <button
              key={p.id}
              type="button"
              onClick={() => {
                if (onProjectChange) onProjectChange(p.path)
                setActiveDropdown(null)
              }}
              className="flex w-full items-center justify-between px-2 py-1.5 text-left text-xs font-semibold rounded-lg hover:bg-muted text-foreground transition-colors"
            >
              <span className="truncate">{p.name}</span>
              {pathsMatch(selectedProjectPath, p.path) && <Check className="h-3 w-3 text-primary" />}
            </button>
          ))}
        </div>,
        document.body
      )}

      {activeDropdown === 'branch' && createPortal(
        <div
          data-dropdown-portal
          className="fixed z-50 w-60 rounded-xl border border-border bg-popover p-1 shadow-lg"
          style={dropdownPos ? { top: dropdownPos.top !== undefined ? `${dropdownPos.top}px` : undefined, bottom: dropdownPos.bottom !== undefined ? `${dropdownPos.bottom}px` : undefined, left: `${dropdownPos.left}px` } : undefined}
        >
          {branches.map((b) => (
            <button
              key={b}
              type="button"
              onClick={() => {
                setBranch(b)
                setActiveDropdown(null)
              }}
              className="flex w-full items-center justify-between px-2 py-1.5 text-left text-xs font-semibold rounded-lg hover:bg-muted text-foreground transition-colors"
            >
              <span className="truncate">{b}</span>
              {branch === b && <Check className="h-3 w-3 text-primary" />}
            </button>
          ))}
        </div>,
        document.body
      )}

      {cwOpen && cwPos && createPortal(
        <div
          role="dialog"
          aria-modal="false"
          aria-label="Context window"
          className="fixed z-50 rounded-xl border border-border bg-popover p-3 shadow-xl"
          style={{ width: '232px', bottom: `${cwPos.bottom}px`, left: `${cwPos.left}px` }}
        >
          <p className="text-xs font-semibold text-foreground">
            {cwPct.toFixed(1)}% used
          </p>
          <p className="text-[10px] text-muted-foreground mt-0.5">
            {ctxwinUsed.toLocaleString()} / {ctxwinLimit.toLocaleString()} tokens
          </p>
          {sessionUsage && (
            <div className="mt-1 border-t border-border pt-1 text-[10px] text-muted-foreground space-y-0.5">
              <p>Current segment cache hit: {cacheRate(currentUsageSegment?.cache_hit_tokens ?? 0, currentUsageSegment?.cache_input_tokens ?? 0)}</p>
              <p>Lifetime cache hit: {cacheRate(sessionUsage.lifetime.cache_hit_tokens, sessionUsage.lifetime.cache_input_tokens)}</p>
              <p>Current cached tokens: {(currentUsageSegment?.cache_hit_tokens ?? 0).toLocaleString()} hit / {(currentUsageSegment?.cache_miss_tokens ?? 0).toLocaleString()} miss</p>
              <p>Lifetime cached tokens: {sessionUsage.lifetime.cache_hit_tokens.toLocaleString()} hit / {sessionUsage.lifetime.cache_miss_tokens.toLocaleString()} miss</p>
            </div>
          )}
        </div>,
        document.body
      )}

      {disabled && !showL2Selectors && (
        <p className="mt-2 text-center text-[11px] text-muted-foreground">
          Create a new session from the sidebar to get started
        </p>
      )}
    </div>
  )
}
