import { render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChatDesignPanel } from './ChatDesignPanel'
import { ACTIVE_TABS_KEY, LEGACY_ACTIVE_TAB_KEY } from './designTabs'

const OTHER_DIR = '/repos/other/.soloqueue/design'
const OTHER_FILE = `${OTHER_DIR}/landing.html`
const VBRPG = '/repos/vbrpg'
const VBRPG_DIR = `${VBRPG}/.soloqueue/design`

const mocks = vi.hoisted(() => ({
  listFiles: vi.fn(),
  readFile: vi.fn(),
  saveFile: vi.fn(),
  getHealthInfo: vi.fn(),
  session: { id: 'l2:s1', project_path: '/repos/vbrpg', group: 'g' } as Record<string, unknown>,
}))

vi.mock('@/lib/api', () => ({
  listFiles: mocks.listFiles,
  readFile: mocks.readFile,
  saveFile: mocks.saveFile,
  getHealthInfo: mocks.getHealthInfo,
}))

vi.mock('@/stores/chatStore', () => {
  const state = () => ({ sessions: [mocks.session], activeSessionId: mocks.session.id })
  const useChatStore = (selector: (s: ReturnType<typeof state>) => unknown) => selector(state())
  useChatStore.getState = state
  return { useChatStore }
})

vi.mock('@/components/DesignPreview', () => ({
  DesignPreview: ({ htmlContent }: { htmlContent: string }) => (
    <div data-testid="design-preview">{htmlContent}</div>
  ),
}))

function renderPanel(onDesignContextChange = vi.fn()) {
  render(
    <ChatDesignPanel
      isDesignMode
      onDesignModeToggle={() => {}}
      panelWidth={600}
      selectedProjectPath=""
      selectedGroup=""
      onDesignContextChange={onDesignContextChange}
    />,
  )
  return onDesignContextChange
}

function notFound() {
  return Object.assign(new Error('directory not found'), { status: 404 })
}

describe('ChatDesignPanel', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    mocks.session = { id: 'l2:s1', project_path: VBRPG, group: 'g' }
    mocks.readFile.mockResolvedValue('<html><body>OTHER PROJECT</body></html>')
  })

  it('does not preview another project\'s file when this design directory is missing', async () => {
    // A tab left over from another project, under both the legacy global key
    // and the per-directory map.
    localStorage.setItem(LEGACY_ACTIVE_TAB_KEY, OTHER_FILE)
    localStorage.setItem(ACTIVE_TABS_KEY, JSON.stringify({ [VBRPG_DIR]: OTHER_FILE }))
    mocks.listFiles.mockRejectedValue(notFound())

    const onContext = renderPanel()

    await waitFor(() => expect(mocks.listFiles).toHaveBeenCalledWith(VBRPG_DIR))
    await waitFor(() => expect(screen.getByText('New Sketch')).toBeTruthy())
    expect(mocks.readFile).not.toHaveBeenCalled()
    expect(screen.queryByTestId('design-preview')).toBeNull()
    expect(onContext).toHaveBeenLastCalledWith({ activeDesignFile: undefined, hasDrawings: false })
  })

  it('restores the tab remembered for this design directory', async () => {
    const own = `${VBRPG_DIR}/b.html`
    localStorage.setItem(ACTIVE_TABS_KEY, JSON.stringify({ [VBRPG_DIR]: own, [OTHER_DIR]: OTHER_FILE }))
    mocks.listFiles.mockResolvedValue([
      { name: 'a.html', path: `${VBRPG_DIR}/a.html`, ext: '.html', isDir: false, size: 1, modTime: '' },
      { name: 'b.html', path: own, ext: '.html', isDir: false, size: 1, modTime: '' },
    ])
    mocks.readFile.mockResolvedValue('<html><body>VBRPG B</body></html>')

    renderPanel()

    await waitFor(() => expect(screen.getByTestId('design-preview').textContent).toContain('VBRPG B'))
    expect(mocks.readFile).toHaveBeenCalledWith(own)
    expect(mocks.readFile).not.toHaveBeenCalledWith(OTHER_FILE)
  })
})
