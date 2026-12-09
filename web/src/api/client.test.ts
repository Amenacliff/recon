import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError, isStale, setUnauthorizedHandler, tokenStore } from './client'

const reply = (status: number, body?: unknown) =>
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }),
  )

afterEach(() => vi.restoreAllMocks())

describe('api client', () => {
  it('sends the session token', async () => {
    tokenStore.set('tok')
    const f = reply(200, { id: 'u', email: 'a@b.c', name: null })
    await api.me()
    expect(new Headers(f.mock.calls[0]![1]!.headers).get('Authorization')).toBe('Bearer tok')
  })
  it('signs out on a 401', async () => {
    tokenStore.set('tok')
    const signedOut = vi.fn()
    setUnauthorizedHandler(signedOut)
    reply(401, { error: { code: 'unauthorized', message: 'missing or invalid session token' } })
    await expect(api.reconciliation()).rejects.toBeInstanceOf(ApiError)
    expect(signedOut).toHaveBeenCalledOnce()
    expect(tokenStore.get()).toBeNull()
  })
  it("turns the API's errors into ApiError with its code", async () => {
    reply(409, { error: { code: 'matches_changed', message: 'reload' } })
    const e = await api.confirm(['m']).catch((x) => x)
    expect(e).toMatchObject({ status: 409, code: 'matches_changed', message: 'reload' })
    expect(isStale(e)).toBe(true)
  })
  it('handles 204 and non-JSON errors', async () => {
    reply(204)
    await expect(api.reset('l')).resolves.toBeUndefined()
    vi.restoreAllMocks()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('<html>bad gateway</html>', { status: 502, statusText: 'Bad Gateway' }))
    await expect(api.reconciliation()).rejects.toMatchObject({ status: 502, code: 'http_error' })
  })
})
