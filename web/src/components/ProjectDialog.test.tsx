import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { ProjectDialog } from './ProjectDialog'

const mocks = vi.hoisted(() => ({
  createProject: vi.fn(),
  updateProject: vi.fn(),
  toastSuccess: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  createProject: mocks.createProject,
  updateProject: mocks.updateProject,
}))

vi.mock('@/lib/i18n', () => {
  const t = (key: string) => key
  return { useTranslation: () => ({ t }) }
})

vi.mock('sonner', () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn() },
}))

const project = { id: 'site', name: 'Site', path: '/work/site', description: 'old' }

describe('ProjectDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.updateProject.mockImplementation(async (_id: string, data: object) => ({ ...project, ...data }))
    mocks.createProject.mockImplementation(async (data: object) => data)
  })

  it('stays open with feedback after an edit', async () => {
    const onOpenChange = vi.fn()
    const onSave = vi.fn()
    render(<ProjectDialog open onOpenChange={onOpenChange} onSave={onSave} editProject={project} />)

    fireEvent.change(screen.getByDisplayValue('old'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'projects.saveChanges' }))

    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith('projects.projectUpdated'))
    expect(mocks.updateProject).toHaveBeenCalledWith('site', expect.objectContaining({ description: '' }))
    expect(onSave).toHaveBeenCalledTimes(1)
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
  })

  it('closes with feedback after a create', async () => {
    const onOpenChange = vi.fn()
    render(<ProjectDialog open onOpenChange={onOpenChange} onSave={vi.fn()} />)

    fireEvent.change(screen.getByPlaceholderText('projects.projectNamePlaceholder'), { target: { value: 'New' } })
    fireEvent.change(screen.getByPlaceholderText('projects.workingDirPlaceholder'), { target: { value: '/work/new' } })
    fireEvent.click(screen.getByRole('button', { name: 'projects.createProjectBtn' }))

    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith('projects.projectCreated'))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })
})
