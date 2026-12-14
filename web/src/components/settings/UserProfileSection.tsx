import { useEffect, useState } from 'react'
import { Loader2, Sparkles, Undo2, UserRound } from 'lucide-react'
import { toast } from 'sonner'
import {
  draftUserProfile,
  getUserProfile,
  proposeUserProfilePatch,
  saveUserProfile,
  undoUserProfile,
} from '@/lib/api'
import { APIError } from '@/lib/api/core'
import { describeProfileError } from '@/lib/profile-errors'
import { useTranslation } from '@/lib/i18n'
import type { UserProfile, UserProfileDraft, UserProfilePatch, UserProfilePatchProposal } from '@/types'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { MarkdownPreview } from '@/components/ui/markdown-preview'
import { Textarea } from '@/components/ui/textarea'

/** Over the recommended size is a reminder, not an error. */
const OVER_BUDGET_CLASS = 'text-amber-600 dark:text-amber-400'

type Mode = 'view' | 'edit' | 'generate' | 'update'

const byteLength = (s: string) => new TextEncoder().encode(s).length

/** Current value of a template field, read from "- <field>: <value>" lines. */
export function fieldValue(content: string, field: string): string {
  const prefix = `- ${field}:`
  for (const line of content.split('\n')) {
    const trimmed = line.trim()
    if (trimmed.startsWith(prefix)) return trimmed.slice(prefix.length).trim()
  }
  return ''
}

export function UserProfileSection() {
  const { t } = useTranslation()
  const [profile, setProfile] = useState<UserProfile | null>(null)
  const [mode, setMode] = useState<Mode>('view')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  const [draft, setDraft] = useState('')
  const [answers, setAnswers] = useState<Record<string, string>>({})
  const [text, setText] = useState('')
  const [proposal, setProposal] = useState<{
    patches: UserProfilePatch[]
    baseHash: string
    mode: UserProfilePatchProposal['mode']
    reason?: UserProfilePatchProposal['reason']
    projectedBytes?: number
  } | null>(null)
  const [selected, setSelected] = useState<boolean[]>([])

  useEffect(() => {
    // Load once; later changes come from the responses of our own mutations.
    let cancelled = false
    getUserProfile()
      .then((data) => {
        if (!cancelled) setProfile(data)
      })
      .catch((e: unknown) => {
        if (!cancelled) setError(e instanceof Error ? e.message : 'Failed to load profile')
      })
    return () => {
      cancelled = true
    }
  }, [])

  const fieldLabel = (field: string, index: number) => {
    const key = `profile.field${index}`
    const translated = t(key)
    return translated === key ? field : translated
  }

  const reset = () => {
    setMode('view')
    setDraft('')
    setAnswers({})
    setText('')
    setProposal(null)
    setSelected([])
    setError(null)
  }

  const describe = (e: unknown) => {
    if (e instanceof APIError && e.message === 'ai_unavailable') return t('profile.aboutAiUnavailable')
    if (e instanceof APIError && e.status === 409) return t('profile.aboutConflict')
    if (e instanceof APIError && e.status === 502) return t('profile.aboutAiFailed')
    return describeProfileError(e, t)
  }

  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    setNotice(null)
    try {
      await fn()
    } catch (e) {
      setError(describe(e))
    } finally {
      setBusy(false)
    }
  }

  const startEdit = () => {
    setDraft(profile?.content ?? '')
    setMode('edit')
  }

  const handleDraft = () =>
    run(async () => {
      const result: UserProfileDraft = await draftUserProfile({ answers, text })
      setDraft(result.content)
      if (result.source === 'template') setNotice(t('profile.aboutDraftTemplate'))
      setMode('edit')
    })

  const handlePropose = () =>
    run(async () => {
      const result = await proposeUserProfilePatch(text)
      setProposal({
        patches: result.patches,
        baseHash: result.base_hash,
        mode: result.mode,
        reason: result.reason,
        projectedBytes: result.projected_bytes,
      })
      setSelected(result.patches.map(() => true))
    })

  const handleSaveContent = () =>
    run(async () => {
      setProfile(await saveUserProfile({ content: draft, expected_hash: profile?.hash }))
      reset()
      toast.success(t('common.saved'))
    })

  const handleApply = () =>
    run(async () => {
      if (!proposal) return
      const patches = proposal.patches.filter((_, i) => selected[i])
      if (patches.length === 0) {
        reset()
        return
      }
      setProfile(await saveUserProfile({ patches, expected_hash: proposal.baseHash }))
      reset()
      toast.success(t('common.saved'))
    })

  const handleUndo = () =>
    run(async () => {
      setProfile(await undoUserProfile())
      toast.success(t('profile.aboutUndone'))
    })

  if (!profile) {
    return error ? <div className="text-sm text-destructive">{error}</div> : null
  }

  const aiOff = !profile.ai_available
  const draftOverBudget = byteLength(draft) > profile.budget_bytes
  const hasContent = profile.content.trim() !== ''
  const storedOverBudget = byteLength(profile.content) > profile.budget_bytes

  return (
    <div className="border rounded-lg bg-card p-5 shadow-sm" data-testid="user-profile-section">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <UserRound className="h-4 w-4 shrink-0 text-foreground" />
          <h3 className="text-sm font-bold text-foreground">{t('profile.aboutTitle')}</h3>
          <Badge variant="secondary" className={`text-[10px] shrink-0 ${storedOverBudget ? OVER_BUDGET_CLASS : ''}`}>
            {byteLength(profile.content)} / {profile.budget_bytes} B
          </Badge>
        </div>
        {mode === 'view' && (
          <div className="flex flex-wrap items-center gap-1">
            {hasContent ? (
              <Button size="sm" variant="outline" className="h-7 gap-1 text-xs" disabled={aiOff} onClick={() => setMode('update')}>
                <Sparkles className="h-3 w-3" />
                {t('profile.aboutUpdate')}
              </Button>
            ) : (
              <Button size="sm" className="h-7 gap-1 text-xs" disabled={aiOff} onClick={() => setMode('generate')}>
                <Sparkles className="h-3 w-3" />
                {t('profile.aboutGenerate')}
              </Button>
            )}
            <Button size="sm" variant="outline" className="h-7 text-xs" onClick={startEdit}>
              {t('profile.aboutEdit')}
            </Button>
            {profile.can_undo && (
              <Button size="sm" variant="outline" className="h-7 gap-1 text-xs" disabled={busy} onClick={handleUndo}>
                <Undo2 className="h-3 w-3" />
                {t('profile.aboutUndo')}
              </Button>
            )}
          </div>
        )}
      </div>

      <p className="mb-4 text-xs text-muted-foreground">{t('profile.aboutDesc')}</p>
      {storedOverBudget && mode === 'view' && (
        <p role="status" className={`mb-3 text-xs ${OVER_BUDGET_CLASS}`}>
          {t('profile.overBudget', { size: byteLength(profile.content), budget: profile.budget_bytes })}
        </p>
      )}
      {aiOff && mode === 'view' && <p className="mb-3 text-xs text-muted-foreground">{t('profile.aboutAiUnavailable')}</p>}

      {mode === 'view' &&
        (hasContent ? (
          <MarkdownPreview content={profile.content} />
        ) : (
          <p className="text-sm text-muted-foreground">{t('profile.aboutEmpty')}</p>
        ))}

      {mode === 'generate' && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">{t('profile.aboutAnswersHint')}</p>
          {profile.fields.map((field, i) => (
            <label key={field} className="flex flex-col gap-1">
              <span className="text-xs text-muted-foreground">{fieldLabel(field, i)}</span>
              <input
                className="flex h-8 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                value={answers[field] ?? ''}
                onChange={(e) => setAnswers({ ...answers, [field]: e.target.value })}
              />
            </label>
          ))}
          <label className="flex flex-col gap-1">
            <span className="text-xs text-muted-foreground">{t('profile.aboutFreeText')}</span>
            <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={4} spellCheck={false} className="text-xs" />
          </label>
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={busy} onClick={handleDraft}>
              {busy && <Loader2 className="mr-1 h-3 w-3 animate-spin" />}
              {t('profile.aboutRun')}
            </Button>
            <Button size="sm" variant="outline" disabled={busy} onClick={reset}>
              {t('common.cancel')}
            </Button>
          </div>
        </div>
      )}

      {mode === 'update' && !proposal && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">{t('profile.aboutUpdateHint')}</p>
          <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={3} spellCheck={false} className="text-xs" />
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={busy} onClick={handlePropose}>
              {busy && <Loader2 className="mr-1 h-3 w-3 animate-spin" />}
              {t('profile.aboutPropose')}
            </Button>
            <Button size="sm" variant="outline" disabled={busy} onClick={reset}>
              {t('profile.aboutSkip')}
            </Button>
          </div>
        </div>
      )}

      {mode === 'update' && proposal && (
        <div className="space-y-3">
          {proposal.mode === 'memory' && proposal.patches.length > 0 && (
            <p className="text-xs text-muted-foreground">{t('profile.aboutFromMemory')}</p>
          )}
          {proposal.projectedBytes !== undefined && proposal.projectedBytes > profile.budget_bytes && (
            <p role="status" className={`text-xs ${OVER_BUDGET_CLASS}`}>
              {t('profile.aboutProposalTooLarge', { size: proposal.projectedBytes, budget: profile.budget_bytes })}
            </p>
          )}
          {proposal.patches.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {proposal.reason === 'no_evidence'
                ? t('profile.aboutNoEvidence')
                : proposal.reason === 'nothing_new'
                  ? t('profile.aboutNothingNew')
                  : t('profile.aboutNoChanges')}
            </p>
          ) : (
            <ul className="space-y-2">
              {proposal.patches.map((patch, i) => {
                const index = profile.fields.indexOf(patch.field)
                const current = fieldValue(profile.content, patch.field)
                return (
                  <li key={`${patch.field}-${i}`} className="rounded border p-3 text-xs">
                    <label className="flex items-start gap-2">
                      <input
                        type="checkbox"
                        checked={selected[i] ?? false}
                        onChange={(e) => setSelected(selected.map((v, j) => (j === i ? e.target.checked : v)))}
                        className="mt-0.5"
                      />
                      <span className="space-y-1">
                        <span className="block font-medium">{fieldLabel(patch.field, index)}</span>
                        {current && (
                          <span className="block text-muted-foreground">
                            {t('profile.aboutCurrent')}: {current}
                          </span>
                        )}
                        <span className="block">
                          {patch.op === 'remove'
                            ? `${t('profile.aboutRemove')}${patch.old ? `: ${patch.old}` : ''}`
                            : `${t('profile.aboutNew')}: ${patch.op === 'append' ? '+ ' : ''}${patch.new ?? ''}`}
                        </span>
                        {patch.source && (
                          <span className="block text-muted-foreground">
                            {t('profile.aboutSource')}: “{patch.source}”
                          </span>
                        )}
                      </span>
                    </label>
                  </li>
                )
              })}
            </ul>
          )}
          <div className="flex items-center gap-2">
            {proposal.patches.length > 0 && (
              <Button size="sm" disabled={busy || !selected.some(Boolean)} onClick={handleApply}>
                {busy && <Loader2 className="mr-1 h-3 w-3 animate-spin" />}
                {t('profile.aboutApply')}
              </Button>
            )}
            <Button size="sm" variant="outline" disabled={busy} onClick={reset}>
              {proposal.patches.length > 0 ? t('profile.aboutSkip') : t('common.close')}
            </Button>
          </div>
        </div>
      )}

      {mode === 'edit' && (
        <div className="space-y-3">
          {notice && <p className="text-xs text-muted-foreground">{notice}</p>}
          <Textarea
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            rows={10}
            spellCheck={false}
            className="font-mono text-xs leading-relaxed"
          />
          <div className="flex items-center gap-3">
            <Button size="sm" disabled={busy || draft === profile.content} onClick={handleSaveContent}>
              {busy && <Loader2 className="mr-1 h-3 w-3 animate-spin" />}
              {t('common.save')}
            </Button>
            <Button size="sm" variant="outline" disabled={busy} onClick={reset}>
              {t('common.cancel')}
            </Button>
            <span className={`text-[10px] ${draftOverBudget ? OVER_BUDGET_CLASS : 'text-muted-foreground'}`}>
              {t('profile.aboutSizeLimit')}: {byteLength(draft)} / {profile.budget_bytes} B
            </span>
          </div>
          {draftOverBudget && (
            <p role="status" className={`text-xs ${OVER_BUDGET_CLASS}`}>
              {t('profile.overBudget', { size: byteLength(draft), budget: profile.budget_bytes })}
            </p>
          )}
        </div>
      )}

      {error && <p className="mt-3 text-xs text-destructive">{error}</p>}
    </div>
  )
}
