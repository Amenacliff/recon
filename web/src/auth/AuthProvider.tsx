import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, setUnauthorizedHandler, tokenStore } from '@/api/client'
import type { User } from '@/api/types'
import { AuthContext, type Auth } from './context'

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const qc = useQueryClient()
  const [user, setUser] = useState<User | null>(null)
  const [loading, setLoading] = useState(() => tokenStore.get() !== null)

  const signedOut = useCallback(() => {
    setUser(null)
    qc.clear()
  }, [qc])

  useEffect(() => {
    setUnauthorizedHandler(signedOut)
    if (!tokenStore.get()) return
    api
      .me()
      .then(setUser)
      .catch(() => tokenStore.clear())
      .finally(() => setLoading(false))
  }, [signedOut])

  const value = useMemo<Auth>(
    () => ({
      user,
      loading,
      login: async (email, password) => {
        const s = await api.login(email, password)
        tokenStore.set(s.token)
        setUser(s.user)
      },
      signup: async (email, password, name) => {
        const s = await api.signup(email, password, name)
        tokenStore.set(s.token)
        setUser(s.user)
      },
      logout: async () => {
        await api.logout().catch(() => {})
        tokenStore.clear()
        signedOut()
      },
    }),
    [user, loading, signedOut],
  )
  return <AuthContext value={value}>{children}</AuthContext>
}
