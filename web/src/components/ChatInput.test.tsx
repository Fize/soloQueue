import { act, createEvent, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ChatInput } from './ChatInput'
import { checkHarness, getProjectBranches, getSessionModel, uploadFile } from '@/lib/api'

vi.mock('@/lib/api', () => ({
  checkHarness: vi.fn().mockResolvedValue({state:'ready', models:[{id:'opus', efforts:['high']}]}),
  listSlashCommands: vi.fn().mockResolvedValue([]),
  getProjectBranches: vi.fn().mockResolvedValue(['main']),
  uploadFile: vi.fn(),
  getSessionModel: vi.fn().mockResolvedValue({
    selection: null,
    effective: { provider_id: 'deepseek', model_id: 'flash', name: 'Flash' },
    source: 'default',
  }),
  setSessionModel: vi.fn(),
  listModels: vi.fn().mockResolvedValue([]),
  listProviders: vi.fn().mockResolvedValue([]),
}))

const mockedUploadFile = vi.mocked(uploadFile)

beforeEach(() => {
  mockedUploadFile.mockReset()
  mockedUploadFile.mockResolvedValue({ name: 'uploaded.png', path: '/uploads/uploaded.png', size: 10 })
  let objectUrlId = 0
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: vi.fn(() => `blob:test-${++objectUrlId}`),
  })
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: vi.fn(),
  })
})

const project = {
  id: 'project-1',
  name: 'Project One',
  path: '/projects/one',
  description: '',
  created_at: '',
  updated_at: '',
}

function renderInput(overrides: Partial<React.ComponentProps<typeof ChatInput>> = {}) {
  const props: React.ComponentProps<typeof ChatInput> = {
    onSend: vi.fn(),
    onCancel: vi.fn(),
    streaming: false,
    delegating: false,
    disabled: false,
    showL2Selectors: true,
    groups: ['dev'],
    projects: [project],
    selectedGroup: 'dev',
    selectedProjectPath: '',
    onGroupChange: vi.fn(),
    onProjectChange: vi.fn(),
    ...overrides,
  }

  return { ...render(<ChatInput {...props} />), props }
}

describe('ChatInput stop button', () => {
  it.each(['processing', 'streaming', 'delegating'] as const)('shows a clickable glow only while %s', async (state) => {
    const { props, rerender } = renderInput({ [state]: true, disabled: state === 'delegating' })
    const stop = screen.getByRole('button', { name: 'Stop' })
    expect(stop).toHaveClass('composer-stop')
    await userEvent.click(stop)
    expect(props.onCancel).toHaveBeenCalledTimes(1)

    rerender(<ChatInput {...props} processing={false} streaming={false} delegating={false} disabled={false} />)
    expect(screen.queryByRole('button', { name: 'Stop' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send message' })).toBeInTheDocument()
  })
})

describe('ChatInput engine', () => {
  it('loads CLI choices only on opening the engine picker', async () => {
    vi.mocked(getSessionModel).mockResolvedValueOnce({
      selection: null, effective: null, source: 'harness', harness: { id: 'claude', model: 'opus', effort: 'high' },
    })
    renderInput({ activeSessionId: 'l2:harness-chat', teamHarness: { id: 'codex' } })
    const badge = await screen.findByTestId('engine-badge')
    expect(badge).toHaveTextContent('Claude Codeopus · high')
    expect(checkHarness).not.toHaveBeenCalled()
    await userEvent.setup().click(badge)
    expect(await screen.findByRole('combobox',{name:'Engine model'})).toBeInTheDocument()
    expect(checkHarness).toHaveBeenCalledTimes(1)
  })

  it('shows what the team would use before the chat exists, and only then', async () => {
    const { rerender, props } = renderInput({ teamHarness: { id: 'pi' } })
    expect(screen.getByTestId('engine-badge')).toHaveTextContent('Pi')
    // An existing chat reports its own engine, here the built-in one.
    rerender(<ChatInput {...props} activeSessionId="l2:native-chat" />)
    expect(await screen.findByRole('button', { name: 'Model' })).toBeInTheDocument()
    expect(screen.queryByTestId('engine-badge')).toBeNull()
  })
})

describe('ChatInput workspace selector', () => {
  it('refreshes read-only branches on session changes and visible polling, recovering after failure', async () => {
    vi.useFakeTimers()
    const branches = vi.mocked(getProjectBranches).mockReset().mockResolvedValue(['main', 'feature'])
    const { props, rerender, unmount } = renderInput({ activeSessionId: 'branch-a', readOnlySelectors: true, selectedProjectPath: project.path })
    try {
      await act(async () => {})
      expect(branches).toHaveBeenCalledTimes(1)
      branches.mockResolvedValue(['feature', 'main'])
      rerender(<ChatInput {...props} activeSessionId="branch-b" />)
      await act(async () => {})
      expect(screen.getByText('feature')).toBeInTheDocument()
      branches.mockResolvedValue(['main', 'feature']).mockRejectedValueOnce(new Error('offline'))
      await act(async () => { await vi.advanceTimersByTimeAsync(20000) })
      expect(branches).toHaveBeenCalledTimes(4)
      expect(screen.getByText('main')).toBeInTheDocument()
    } finally {
      unmount()
      expect(vi.getTimerCount()).toBe(0)
      branches.mockResolvedValue(['main'])
      vi.useRealTimers()
    }
  })
  it('restores an unsent session draft after the input unmounts and remounts', async () => {
    const user = userEvent.setup()
    const first = renderInput({ activeSessionId: 'draft-restore-test' })
    await user.type(screen.getByPlaceholderText('Ask anything...'), 'Keep this draft')
    first.unmount()
    renderInput({ activeSessionId: 'draft-restore-test' })
    expect(screen.getByPlaceholderText('Ask anything...')).toHaveValue('Keep this draft')
  })
  it('keeps drafts separate when switching sessions and clears the accepted draft', async () => {
    const user = userEvent.setup()
    const onSend = vi.fn().mockResolvedValue(true)
    const { rerender } = render(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="draft-a" />)
    const input = screen.getByPlaceholderText('Ask anything...')
    await user.type(input, 'Draft A')
    rerender(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="draft-b" />)
    expect(input).toHaveValue('')
    await user.type(input, 'Draft B')
    rerender(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="draft-a" />)
    expect(input).toHaveValue('Draft A')
    await user.keyboard('{Enter}')
    expect(input).toHaveValue('')
    rerender(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="draft-b" />)
    expect(input).toHaveValue('Draft B')
  })
  it('does not clear another session draft when an earlier send resolves', async () => {
    const user = userEvent.setup()
    let finish!: (value: boolean) => void
    const onSend = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    const { rerender } = render(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="pending-a" />)
    const input = screen.getByPlaceholderText('Ask anything...')
    await user.type(input, 'Send A{Enter}')
    rerender(<ChatInput onSend={onSend} onCancel={vi.fn()} streaming={false} delegating={false} disabled={false} activeSessionId="pending-b" />)
    await user.type(input, 'Draft B')
    await act(async () => finish(true))
    expect(input).toHaveValue('Draft B')
  })
  it('keeps the accepted text out of the box when the composer remounts while sending', async () => {
    const user = userEvent.setup()
    let finish!: (value: boolean) => void
    const onSend = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    const first = renderInput({ onSend, activeSessionId: 'send-remount' })
    await user.type(screen.getByPlaceholderText('Ask anything...'), 'send me{Enter}')
    expect(screen.getByPlaceholderText('Ask anything...')).toHaveValue('')

    // Sending the first message of an empty transcript remounts the composer.
    // The draft is already gone, so the fresh instance stays empty.
    first.unmount()
    renderInput({ onSend, activeSessionId: 'send-remount' })
    expect(screen.getByPlaceholderText('Ask anything...')).toHaveValue('')

    await act(async () => finish(true))
    expect(screen.getByPlaceholderText('Ask anything...')).toHaveValue('')
  })
  it('hands the text back when the send is not accepted', async () => {
    const user = userEvent.setup()
    const onSend = vi.fn().mockResolvedValue(false)
    renderInput({ onSend, activeSessionId: 'send-rejected' })
    const input = screen.getByPlaceholderText('Ask anything...')

    await user.type(input, 'keep me{Enter}')

    await waitFor(() => expect(input).toHaveValue('keep me'))
  })
  it('restores the attachments of a rewound message into the composer', async () => {
    renderInput({ activeSessionId: 'rewind-fill' })

    await act(async () => {
      window.dispatchEvent(
        new CustomEvent('fill-chat-input', {
          detail: { text: '为什么', files: [{ name: 'image.png', path: '/tmp/a b/image.png' }] },
        })
      )
    })

    expect(screen.getByPlaceholderText('Ask anything...')).toHaveValue('为什么')
    // The attachment is served from disk, so it can be re-sent unchanged.
    expect(screen.getByAltText('preview')).toHaveAttribute(
      'src',
      '/api/files/content?path=%2Ftmp%2Fa%20b%2Fimage.png'
    )
  })
  it('renders the session model pill', async () => {
    renderInput({
      activeSessionId: 'session-a',
      modelName: 'route-model-sentinel',
    })

    // The composer owns the route badge; the raw model prop is not echoed.
    expect(screen.queryByText('route-model-sentinel')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Model' })).toHaveTextContent('Flash'),
    )
  })

  it('offers the model picker before a chat exists and reads no session model', async () => {
    // The welcome composer starts a new chat: it shows the pending choice (the
    // configured default until one is made) instead of the L1 session's model,
    // and stays clickable. With no catalog it falls back to the field name.
    vi.mocked(getSessionModel).mockClear()
    renderInput({ activeSessionId: undefined })

    const model = await screen.findByRole('button', { name: 'Model' })
    expect(model).toHaveTextContent('Model')
    expect(model).not.toHaveTextContent('Auto')
    expect(model).toBeEnabled()
    expect(getSessionModel).not.toHaveBeenCalled()
  })

  it('keeps local selected by default even when projects are available', async () => {
    const user = userEvent.setup()
    const onProjectChange = vi.fn()
    renderInput({ onProjectChange })

    expect(screen.getByRole('button', { name: 'Local' })).toBeInTheDocument()
    expect(onProjectChange).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Local' }))
    expect(screen.getByRole('button', { name: 'Project One' })).toBeInTheDocument()
  })

  it('allows switching an existing project selection back to local', async () => {
    const user = userEvent.setup()
    const onProjectChange = vi.fn()
    renderInput({ selectedProjectPath: project.path, onProjectChange })

    await user.click(screen.getByRole('button', { name: 'Project One' }))
    await user.click(screen.getByRole('button', { name: 'Local' }))

    expect(onProjectChange).toHaveBeenCalledWith('')
  })

  it('keeps a bound project when the session resolves a symlink before projects load', () => {
    const { props, rerender } = renderInput({
      projects: [],
      selectedProjectId: project.id,
      selectedProjectPath: '/volumes/data/one',
      readOnlySelectors: true,
    })
    rerender(<ChatInput {...props} projects={[project]} />)

    expect(screen.getByRole('button', { name: 'Project One' })).toBeInTheDocument()
    expect(props.onProjectChange).not.toHaveBeenCalled()
    expect(getProjectBranches).toHaveBeenCalledWith(project.id)
  })

  it('keeps a restored absolute path associated with its tilde-configured project', () => {
    const onProjectChange = vi.fn()
    const tildeProject = { ...project, path: '~/projects/one/' }

    renderInput({
      projects: [tildeProject],
      selectedProjectPath: '/Users/developer/projects/one',
      onProjectChange,
    })

    expect(screen.getByRole('button', { name: 'Project One' })).toBeInTheDocument()
    expect(onProjectChange).not.toHaveBeenCalled()
  })

  it('sends no project path when local is selected', async () => {
    const user = userEvent.setup()
    const onSend = vi.fn()
    renderInput({ onSend })

    await user.type(screen.getByPlaceholderText('Ask anything...'), 'Use the default workspace{enter}')

    expect(onSend).toHaveBeenCalledWith(
      'Use the default workspace',
      undefined,
      'dev',
      undefined,
      undefined,
    )
  })

  it('submits ordinary text while a session is streaming', async () => {
    const user = userEvent.setup()
    const onSend = vi.fn()
    renderInput({ onSend, streaming: true, processing: true })

    await user.type(screen.getByPlaceholderText('Ask anything...'), 'Follow up{enter}')

    expect(onSend).toHaveBeenCalledWith(
      'Follow up',
      undefined,
      'dev',
      undefined,
      undefined,
    )
  })

  it('keeps clear and compact commands local while a session is active', async () => {
    const user = userEvent.setup()
    const onSend = vi.fn()
    renderInput({ onSend, streaming: true, processing: true })
    const input = screen.getByPlaceholderText('Ask anything...')

    await user.type(input, '/clear{enter}')
    await user.clear(input)
    await user.type(input, '/compact{enter}')

    expect(onSend).not.toHaveBeenCalled()
  })
})

describe('ChatInput composer meta row', () => {
  const longBranch = 'feature/composer-v2-ui-polish'

  function setViewportWidth(width: number) {
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: width })
  }

  afterEach(() => {
    setViewportWidth(1024)
    vi.mocked(getProjectBranches).mockResolvedValue(['main'])
  })

  it('keeps a long branch inside its width budget with a middle ellipsis', async () => {
    vi.mocked(getProjectBranches).mockResolvedValue([longBranch])
    renderInput({ activeSessionId: 'branch-budget', selectedProjectPath: project.path })

    const truncated = `…${longBranch.slice(-10)}`
    expect(await screen.findByText(truncated)).toBeInTheDocument()
    expect(screen.queryByText(longBranch)).not.toBeInTheDocument()
    // The full name stays reachable as the tooltip.
    expect(screen.getByTitle(longBranch)).toBeInTheDocument()
  })

  it('hides the ring number in the middle tier but keeps the ring', async () => {
    setViewportWidth(500)
    renderInput({
      activeSessionId: 'tier-b',
      selectedProjectPath: project.path,
      ctxwinLimit: 100_000,
      ctxwinUsed: 42_000,
    })
    await act(async () => {})

    expect(screen.getByRole('button', { name: 'Project One' })).toBeInTheDocument()
    expect(screen.queryByText('42%')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '42% context window' })).toBeInTheDocument()
  })

  it('folds the project segment in the narrow tier', async () => {
    setViewportWidth(400)
    renderInput({
      activeSessionId: 'tier-c',
      selectedProjectPath: project.path,
      ctxwinLimit: 100_000,
      ctxwinUsed: 42_000,
    })
    await act(async () => {})

    expect(screen.getByRole('button', { name: 'dev' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Project One' })).not.toBeInTheDocument()
    expect(screen.queryByText('42%')).not.toBeInTheDocument()
  })

  it('tabs through the card and then the meta row in reading order', async () => {
    const user = userEvent.setup()
    renderInput({
      activeSessionId: 'l1',
      selectedProjectPath: project.path,
      ctxwinLimit: 100_000,
      ctxwinUsed: 42_000,
    })
    await user.type(screen.getByPlaceholderText('Ask anything...'), 'hello')
    await act(async () => {})

    const plus = screen.getByRole('button', { name: 'Add context' })
    const send = screen.getByRole('button', { name: 'Send message' })
    const team = screen.getByRole('button', { name: 'dev' })
    const projectButton = screen.getByRole('button', { name: 'Project One' })
    const branchButton = screen.getByRole('button', { name: 'main' })
    const model = screen.getByRole('button', { name: 'Model' })
    const ring = screen.getByRole('button', { name: '42% context window' })

    for (const expected of [plus, send, team, projectButton, branchButton, model, ring]) {
      await user.tab()
      expect(document.activeElement).toBe(expected)
    }
  })

  it('opens the model panel with ⌘⇧K and closes it with Escape', async () => {
    const user = userEvent.setup()
    renderInput({ activeSessionId: 'shortcut' })
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Model' })).toHaveTextContent('Flash'),
    )

    await user.keyboard('{Meta>}{Shift>}k{/Shift}{/Meta}')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('ChatInput image attachments', () => {
  it('opens the image chooser and uploads selected images only', async () => {
    const user = userEvent.setup()
    const { container } = renderInput()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const clickSpy = vi.spyOn(fileInput, 'click')
    const image = new File(['image'], 'screenshot.png', { type: 'image/png' })
    const secondImage = new File(['image-2'], 'diagram.jpg', { type: 'image/jpeg' })
    const text = new File(['text'], 'notes.txt', { type: 'text/plain' })

    await user.click(screen.getByTitle('Add context'))
    expect(clickSpy).toHaveBeenCalled()

    fireEvent.change(fileInput, { target: { files: [image, secondImage, text] } })

    expect(mockedUploadFile).toHaveBeenCalledTimes(2)
    expect(mockedUploadFile).toHaveBeenCalledWith(image, undefined)
    expect(mockedUploadFile).toHaveBeenCalledWith(secondImage, undefined)
    expect(await screen.findAllByAltText('preview')).toHaveLength(2)
  })

  it('handles image drops, prevents browser navigation, and ignores non-images', () => {
    const { getByPlaceholderText } = renderInput()
    const image = new File(['image'], 'screenshot.png', { type: 'image/png' })
    const text = new File(['text'], 'notes.txt', { type: 'text/plain' })
    const textarea = getByPlaceholderText('Ask anything...')

    const dropEvent = createEvent.drop(textarea, {
      dataTransfer: {
        types: ['Files'],
        files: [image, text],
      },
    })
    fireEvent(textarea, dropEvent)

    expect(dropEvent.defaultPrevented).toBe(true)
    expect(mockedUploadFile).toHaveBeenCalledTimes(1)
    expect(mockedUploadFile).toHaveBeenCalledWith(image, undefined)
  })
})
