import { describe, it, expect, vi, beforeEach } from 'vitest'
import { useConnectionStore } from '@/stores/connectionStore'

import {
  getAgentProfile,
  updateAgentProfile,
  getUserProfile,
  saveUserProfile,
  draftUserProfile,
  proposeUserProfilePatch,
  undoUserProfile,
  resetSoul,
  resetStyle,
  getPersonaState,
  resetPersonaState,
  refreshPersonaState,
  getAgentConfig,
  getTeams,
  getConfig,
  getConfigToml,
  getTools,
  getSkills,
  getMCPConfig,
  updateMCPConfig,
  getFileUrl,
  listFiles,
  startChatGPTLogin,
  deleteProvider,
} from './api'

beforeEach(() => {
  // vitest 4: use spyOn to mock global fetch
  vi.spyOn(globalThis, 'fetch').mockReset()
  useConnectionStore.setState({
    mode: 'local',
    remoteUrl: '',
    backendReady: true,
    backendStatus: { running: true, pid: null, uptime: 0 },
  })
})

function mockResponse(data: unknown, status = 200) {
  vi.mocked(fetch).mockResolvedValueOnce(
    new Response(JSON.stringify(data), {
      status,
      headers: { 'Content-Type': 'application/json' },
    })
  )
}

function mockTextResponse(text: string, status = 200) {
  vi.mocked(fetch).mockResolvedValueOnce(new Response(text, { status }))
}

describe('api', () => {
  describe('agents', () => {
    it('getAgentProfile', async () => {
      mockResponse({ soul: 'soul', style: 'style', rules: 'rules' })
      const profile = await getAgentProfile('main')
      expect(fetch).toHaveBeenCalledWith('/api/agents/main/profile', expect.any(Object))
      expect(profile.soul).toBe('soul')
    })

    it('user profile endpoints use the documented routes and verbs', async () => {
      const profile = { content: '', hash: 'h', budget_bytes: 1536, fields: [], can_undo: false, ai_available: true }
      mockResponse(profile)
      await getUserProfile()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/user-profile', expect.any(Object))

      mockResponse(profile)
      await saveUserProfile({ content: 'x', expected_hash: 'h' })
      expect(fetch).toHaveBeenLastCalledWith(
        '/api/agents/l1/user-profile',
        expect.objectContaining({ method: 'PUT', body: JSON.stringify({ content: 'x', expected_hash: 'h' }) }),
      )

      mockResponse({ content: 'd', source: 'template' })
      await draftUserProfile({ text: 'hi' })
      expect(fetch).toHaveBeenLastCalledWith(
        '/api/agents/l1/user-profile/draft',
        expect.objectContaining({ method: 'POST', body: JSON.stringify({ text: 'hi' }) }),
      )

      mockResponse({ patches: [], base_hash: 'h', mode: 'memory' })
      await proposeUserProfilePatch()
      expect(fetch).toHaveBeenLastCalledWith(
        '/api/agents/l1/user-profile/patch',
        expect.objectContaining({ method: 'POST', body: JSON.stringify({ text: '' }) }),
      )

      mockResponse({ patches: [], base_hash: 'h', mode: 'text' })
      await proposeUserProfilePatch('changed')
      expect(fetch).toHaveBeenLastCalledWith(
        '/api/agents/l1/user-profile/patch',
        expect.objectContaining({ method: 'POST', body: JSON.stringify({ text: 'changed' }) }),
      )

      mockResponse(profile)
      await undoUserProfile()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/user-profile/undo', expect.objectContaining({ method: 'POST' }))

      mockResponse({ soul: 'x', style: '- Name: A', rules: '' })
      await resetStyle()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/style/reset', expect.objectContaining({ method: 'POST' }))

      mockResponse({ soul: 'default', style: '', rules: '' })
      await resetSoul()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/soul/reset', expect.objectContaining({ method: 'POST' }))
    })

    it('persona state is read via GET and cleared via POST only', async () => {
      mockResponse({ exists: false })
      await getPersonaState()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/persona-state', expect.any(Object))
      mockResponse({ exists: true, changed: 'no field changes' })
      await refreshPersonaState()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/persona-state/refresh', expect.objectContaining({ method: 'POST' }))
      mockResponse({ exists: false })
      await resetPersonaState()
      expect(fetch).toHaveBeenLastCalledWith('/api/agents/l1/persona-state/reset', expect.objectContaining({ method: 'POST' }))
    })

    it('updateAgentProfile', async () => {
      mockResponse({ soul: 'new', rules: '' })
      await updateAgentProfile('main', { soul: 'new' })
      expect(fetch).toHaveBeenCalledWith(
        '/api/agents/main/profile',
        expect.objectContaining({ method: 'PUT' })
      )
    })

    it('getAgentConfig', async () => {
      mockResponse({
        raw_config: '',
        system_prompt: '',
        name: '',
        description: '',
        model: '',
        group: '',
        is_leader: false,
        mcp_servers: [],
      })
      await getAgentConfig('main')
      expect(fetch).toHaveBeenCalledWith('/api/agents/main/config', expect.any(Object))
    })

    it('getTeams', async () => {
      mockResponse({ teams: [] })
      const result = await getTeams()
      expect(result.teams).toEqual([])
    })
  })

  describe('config', () => {
    it('getConfig', async () => {
      mockResponse({ session: {} })
      await getConfig()
      expect(fetch).toHaveBeenCalledWith('/api/config', expect.any(Object))
    })

    it('getConfigToml', async () => {
      mockTextResponse('[server]\nport = 8765')
      const toml = await getConfigToml()
      expect(toml).toContain('port')
    })

    it('starts ChatGPT login through the configured backend with the mutation header', async () => {
      useConnectionStore.setState({ mode: 'remote', remoteUrl: 'https://backend.example' })
      mockResponse({ authorizationUrl: 'https://auth.openai.com/authorize' })
      await expect(startChatGPTLogin()).resolves.toEqual({
        authorizationUrl: 'https://auth.openai.com/authorize',
      })
      const [target, init] = vi.mocked(fetch).mock.calls[0]
      expect(target).toBe('https://backend.example/api/config/providers/chatgpt/chatgpt/login')
      expect(init).toEqual(expect.objectContaining({ method: 'POST' }))
      expect(new Headers((init as RequestInit).headers).get('X-SoloQueue-Account-Mutation')).toBe(
        '1'
      )
    })

    it('confirms credential cleanup when deleting the ChatGPT provider', async () => {
      mockResponse({ deleted: 'chatgpt' })
      await deleteProvider('chatgpt')
      const [, init] = vi.mocked(fetch).mock.calls[0]
      expect(new Headers((init as RequestInit).headers).get('X-SoloQueue-Account-Mutation')).toBe(
        '1'
      )
    })
  })

  describe('tools & skills', () => {
    it('getTools', async () => {
      mockResponse({ tools: [], total: 0 })
      await getTools()
      expect(fetch).toHaveBeenCalledWith('/api/tools', expect.any(Object))
    })

    it('getSkills', async () => {
      mockResponse({ skills: [], total: 0 })
      await getSkills()
      expect(fetch).toHaveBeenCalledWith('/api/skills', expect.any(Object))
    })
  })

  describe('mcp', () => {
    it('getMCPConfig', async () => {
      mockResponse({ mcpServers: {} })
      const cfg = await getMCPConfig()
      expect(cfg.mcpServers).toEqual({})
    })

    it('updateMCPConfig', async () => {
      mockResponse({ mcpServers: { srv: { command: 'npx', args: [] } } })
      await updateMCPConfig({ mcpServers: { srv: { command: 'npx', args: [] } } })
      expect(fetch).toHaveBeenCalledWith('/api/mcp', expect.objectContaining({ method: 'PATCH' }))
    })
  })

  describe('files', () => {
    it('getFileUrl', () => {
      const url = getFileUrl('/path/to/file.ts')
      expect(url).toBe('/api/files/content?path=%2Fpath%2Fto%2Ffile.ts')
    })

    it('listFiles', async () => {
      mockResponse([
        { name: 'a.ts', path: '/a.ts', size: 10, isDir: false, ext: '.ts', modTime: '' },
      ])
      const files = await listFiles('/dir')
      expect(fetch).toHaveBeenCalledWith('/api/files/list?dir=%2Fdir', expect.any(Object))
      expect(files).toHaveLength(1)
    })
  })
})
