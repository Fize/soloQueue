import { useConnectionStore, ensureBackendReady } from '@/stores/connectionStore'

export const API_BASE = '/api'

export type ApiRequestOptions = RequestInit & { waitForBackend?: boolean }

export type ConditionalResponse<T> =
  | { status: 'modified'; data: T; etag: string | null }
  | { status: 'not-modified'; etag: string | null }

export class APIError extends Error {
  status: number
  code?: string
  /** Structured fields of a JSON error body beyond `error` and `code`. */
  details?: Record<string, unknown>

  constructor(message: string, status: number, code?: string, details?: Record<string, unknown>) {
    super(message)
    this.name = 'APIError'
    this.status = status
    this.code = code
    this.details = details
  }
}

function resolveUrl(path: string, root: boolean): string {
  const normalizedPath = path.startsWith('/') ? path : `/${path}`
  const backendPath = root ? normalizedPath : `${API_BASE}${normalizedPath}`
  const base = useConnectionStore.getState().getEffectiveBaseUrl()
  return base ? `${base}${backendPath}` : backendPath
}

function buildHeaders(options: RequestInit | undefined): Headers {
  const headers = new Headers(options?.headers)
  const body = options?.body
  const isFormData = typeof FormData !== 'undefined' && body instanceof FormData
  if (body != null && !isFormData && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }

  return headers
}

async function throwAPIError(response: Response): Promise<never> {
  const body = await response.text()
  let message = response.statusText || `HTTP ${response.status}`
  let code: string | undefined
  let details: Record<string, unknown> | undefined
  try {
    const parsed = JSON.parse(body) as { error?: string; code?: string } & Record<string, unknown>
    if (parsed.error) message = parsed.error
    code = parsed.code
    const { error: _error, code: _code, ...rest } = parsed
    if (Object.keys(rest).length > 0) details = rest
  } catch {
    // Do not surface arbitrary non-JSON response bodies in the UI. They may
    // contain proxy diagnostics, HTML, or other data unrelated to the API.
  }
  throw new APIError(message, response.status, code, details)
}

async function send(
  path: string,
  options: ApiRequestOptions | undefined,
  root: boolean
): Promise<Response> {
  if (options?.waitForBackend !== false) {
    await ensureBackendReady(10_000)
  }
  const {
    headers: _headers,
    mode: _mode,
    credentials: _credentials,
    cache: _cache,
    waitForBackend: _waitForBackend,
    ...rest
  } = options || {}
  const headers = buildHeaders(options)
  try {
    return await fetch(resolveUrl(path, root), {
      ...rest,
      headers,
      mode: 'cors',
      // Let the deployment boundary decide whether browser-managed credentials
      // (for example an nginx session cookie) apply to this request.
      credentials: options?.credentials ?? 'include',
      cache: 'no-store',
    })
  } catch (err) {
    if (err instanceof TypeError) {
      throw new APIError('Cannot reach backend', 0, 'network_error')
    }
    throw err
  }
}

export async function request<T>(path: string, options?: ApiRequestOptions): Promise<T> {
  return requestJson<T>(path, options)
}

export async function requestJson<T>(path: string, options?: ApiRequestOptions): Promise<T> {
  const response = await send(path, options, false)
  if (!response.ok) await throwAPIError(response)
  if (response.status === 204) return undefined as T

  const body = await response.text()
  if (!body.trim()) return undefined as T
  return JSON.parse(body) as T
}

export async function requestConditionalJson<T>(
  path: string,
  etag?: string,
  options?: ApiRequestOptions
): Promise<ConditionalResponse<T>> {
  const headers = new Headers(options?.headers)
  if (etag) headers.set('If-None-Match', etag)
  const response = await send(path, { ...options, headers }, false)
  const responseETag = response.headers.get('ETag')
  if (response.status === 304) return { status: 'not-modified', etag: responseETag ?? etag ?? null }
  if (!response.ok) await throwAPIError(response)
  return { status: 'modified', data: (await response.json()) as T, etag: responseETag }
}

export async function requestRootJson<T>(path: string, options?: ApiRequestOptions): Promise<T> {
  const response = await send(path, options, true)
  if (!response.ok) await throwAPIError(response)
  if (response.status === 204) return undefined as T

  const body = await response.text()
  if (!body.trim()) return undefined as T
  return JSON.parse(body) as T
}

export async function requestText(path: string, options?: ApiRequestOptions): Promise<string> {
  const response = await send(path, options, false)
  if (!response.ok) await throwAPIError(response)
  return response.text()
}

export async function requestBlob(path: string, options?: ApiRequestOptions): Promise<Blob> {
  const response = await send(path, options, false)
  if (!response.ok) await throwAPIError(response)
  return response.blob()
}

export async function requestConditionalBlob(
  path: string,
  etag?: string,
  options?: ApiRequestOptions
): Promise<ConditionalResponse<Blob>> {
  const headers = new Headers(options?.headers)
  if (etag) headers.set('If-None-Match', etag)
  const response = await send(path, { ...options, headers }, false)
  const responseETag = response.headers.get('ETag')
  if (response.status === 304) return { status: 'not-modified', etag: responseETag ?? etag ?? null }
  if (!response.ok) await throwAPIError(response)
  return { status: 'modified', data: await response.blob(), etag: responseETag }
}

export async function requestForm<T>(
  path: string,
  formData: FormData,
  options?: ApiRequestOptions
): Promise<T> {
  return requestJson<T>(path, { ...options, body: formData })
}

export function getErrorMessage(err: unknown): string {
  return err instanceof Error && err.message ? err.message : 'Network error'
}

export function getFileUrl(path: string): string {
  return resolveUrl(`/files/content?path=${encodeURIComponent(path)}`, false)
}
