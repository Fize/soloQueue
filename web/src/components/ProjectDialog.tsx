import { useState } from 'react'
import { createProject, updateProject } from '@/lib/api'
import type { Project } from '@/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Label } from '@/components/ui/label'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Loader2 } from 'lucide-react'
import { toast } from 'sonner'
import { useTranslation } from '@/lib/i18n'

// Creates or edits a project. Projects are managed where they are used — in
// the sidebar — so this dialog is shared rather than owned by a settings page.
interface ProjectDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Called with the saved project after a successful create or update. */
  onSave: (project: Project) => void
  editProject?: Project | null
}

export function ProjectDialog({ open, onOpenChange, onSave, editProject }: ProjectDialogProps) {
  const [name, setName] = useState(() => editProject?.name || '')
  const [path, setPath] = useState(() => editProject?.path || '')
  const [description, setDescription] = useState(() => editProject?.description || '')
  const [worktreeSetup, setWorktreeSetup] = useState(() => editProject?.worktree_setup || '')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { t } = useTranslation()

  const isEdit = !!editProject

  // Auto-derive slug from name; only user-editable for new projects
  const derivedId = name.trim().toLowerCase().replace(/\s+/g, '-')

  const handleSave = async () => {
    if (!name.trim()) {
      setError(t('projects.projectNameRequired'))
      return
    }
    if (!path.trim()) {
      setError(t('projects.workingDirRequired'))
      return
    }

    setSaving(true)
    setError(null)
    try {
      const saved = isEdit
        ? await updateProject(editProject!.id, {
            name: name.trim(),
            path: path.trim(),
            description: description.trim(),
            worktree_setup: worktreeSetup.trim(),
          })
        : await createProject({
            id: derivedId,
            name: name.trim(),
            path: path.trim(),
            description: description.trim(),
            worktree_setup: worktreeSetup.trim(),
          })
      onSave(saved)
      if (isEdit) {
        toast.success(t('projects.projectUpdated'))
      } else {
        toast.success(t('projects.projectCreated'))
        onOpenChange(false)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('projects.failedToSave'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="sm">
        <DialogHeader>
          <DialogTitle>{isEdit ? t('projects.editProject') : t('projects.createProject')}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? t('projects.updateProject', { name: editProject?.name })
              : t('projects.addProjectDesc')}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 my-2 text-left">
          <Input
            label={t('projects.projectNameLabel')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('projects.projectNamePlaceholder')}
          />

          <div className="flex flex-col gap-1.5">
            <Label>{t('projects.workingDirPath')}</Label>
            <div className="flex gap-1.5">
              <Input
                value={path}
                onChange={(e) => setPath(e.target.value)}
                placeholder={t('projects.workingDirPlaceholder')}
                className="flex-1"
              />
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label>{t('projects.description')}</Label>
            <Textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={3}
              placeholder={t('projects.descPlaceholder')}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Input
              label={t('projects.worktreeSetup')}
              value={worktreeSetup}
              onChange={(e) => setWorktreeSetup(e.target.value)}
              placeholder={t('projects.worktreeSetupPlaceholder')}
              className="font-mono"
            />
            <p className="text-[11px] text-muted-foreground">{t('projects.worktreeSetupHelp')}</p>
          </div>
        </div>

        {error && <p className="text-xs text-destructive text-left">{error}</p>}

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={saving}>
            {t('common.cancel')}
          </Button>
          <Button onClick={handleSave} disabled={saving}>
            {saving ? (
              <>
                <Loader2 className="mr-1 h-3 w-3 animate-spin" />
                {t('common.saving')}
              </>
            ) : isEdit ? (
              t('projects.saveChanges')
            ) : (
              t('projects.createProjectBtn')
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
