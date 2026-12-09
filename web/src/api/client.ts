import type {
  DocumentDetail,
  Document,
  ManualMatch,
  ReconView,
  Session,
  UploadResult,
  User,
} from './types'

const TOKEN_KEY = 'recon.token'

// The session token lives in localStorage so a reload keeps you signed in.
// Anything script on the page can read it; M13 (OIDC, httpOnly cookies)
// replaces this before real client data goes near it.
export const tokenStore = {
  get: () => localStorage.getItem(TOKEN_KEY),
  set: (t: string) => localStorage.setItem(TOKEN_KEY, t),
  clear: () => localStorage.removeItem(TOKEN_KEY),
}

/** An error the API returned: {"error": {"code", "message"}}. */
export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

let onUnauthorized: () => void = () => {}
/** Called when any request comes back 401 (the session ended). */
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}

export async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  const token = tokenStore.get()
  if (token) headers.set('Authorization', `Bearer ${token}`)
  if (init.body && !(init.body instanceof FormData)) headers.set('Content-Type', 'application/json')

  const res = await fetch(path, { ...init, headers })
  if (res.status === 401 && token) {
    tokenStore.clear()
    onUnauthorized()
  }
  if (!res.ok) {
    let code = 'http_error'
    let message = res.statusText || `Request failed (${res.status})`
    try {
      const body = await res.json()
      if (body?.error) ({ code, message } = body.error)
    } catch {
      /* not JSON */
    }
    throw new ApiError(res.status, code, message)
  }
  if (res.status === 204) return undefined as T
  return res.json() as Promise<T>
}

const post = <T>(path: string, body?: unknown) =>
  request<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })

export const api = {
  signup: (email: string, password: string, name: string) =>
    post<Session>('/v1/auth/signup', { email, password, name }),
  login: (email: string, password: string) => post<Session>('/v1/auth/login', { email, password }),
  logout: () => post<void>('/v1/auth/logout'),
  forgotPassword: (email: string) => post<{ message: string }>('/v1/auth/forgot-password', { email }),
  resetPassword: (token: string, newPassword: string) =>
    post<void>('/v1/auth/reset-password', { token, new_password: newPassword }),
  me: () => request<User>('/v1/me'),

  documents: () => request<{ documents: Document[] }>('/v1/documents?limit=200').then((r) => r.documents),
  document: (id: string) => request<DocumentDetail>(`/v1/documents/${id}`),
  documentFile: (id: string) => request<{ url: string; expires_at: string }>(`/v1/documents/${id}/file`),
  upload: (files: File[]) => {
    const form = new FormData()
    for (const f of files) form.append('files', f)
    return request<{ documents: UploadResult[] }>('/v1/documents', { method: 'POST', body: form }).then(
      (r) => r.documents,
    )
  },

  reconciliation: () => request<ReconView>('/v1/reconciliation'),
  confirm: (matchIds: string[]) =>
    post<{ confirmed_lines: number }>('/v1/reconciliation/confirm', { match_ids: matchIds }),
  reject: (lineId: string, note: string) => post<void>(`/v1/reconciliation/lines/${lineId}/reject`, { note }),
  reset: (lineId: string) => post<void>(`/v1/reconciliation/lines/${lineId}/reset`),
  match: (lineId: string, m: ManualMatch) => post<void>(`/v1/reconciliation/lines/${lineId}/match`, m),
  dismissFlag: (flagId: string, note: string) =>
    post<void>(`/v1/reconciliation/flags/${flagId}/dismiss`, { note }),
  reopenFlag: (flagId: string) => post<void>(`/v1/reconciliation/flags/${flagId}/reopen`),
}

/** Errors that mean "what you saw is out of date": reload and look again. */
export const isStale = (e: unknown) =>
  e instanceof ApiError && ['matches_changed', 'already_confirmed', 'nothing_proposed'].includes(e.code)
