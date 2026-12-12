import { Loader2 } from 'lucide-react'
import { BrowserRouter, Navigate, Route, Routes, useLocation } from 'react-router'
import { Toaster } from 'sonner'
import { AuthProvider } from '@/auth/AuthProvider'
import { useAuth } from '@/auth/context'
import { Layout } from '@/components/Layout'
import { useLiveEvents } from '@/live/useLiveEvents'
import { ForgotPassword, Login, ResetPassword, Signup } from '@/routes/auth/AuthPages'
import { AskPage } from '@/routes/ask/AskPage'
import { DocumentsPage } from '@/routes/documents/DocumentsPage'
import { OverviewPage } from '@/routes/overview/OverviewPage'
import { ReviewPage } from '@/routes/review/ReviewPage'

function RequireAuth({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  const location = useLocation()
  useLiveEvents(!!user)
  if (loading)
    return (
      <div className="grid min-h-dvh place-items-center text-ink-faint">
        <Loader2 className="size-5 animate-spin" />
      </div>
    )
  if (!user) return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />
  return children
}

function GuestOnly({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  if (loading) return null
  return user ? <Navigate to="/" replace /> : children
}

export function App() {
  return (
    <BrowserRouter>
      <AuthProvider>
        <Routes>
          <Route path="/login" element={<GuestOnly><Login /></GuestOnly>} />
          <Route path="/signup" element={<GuestOnly><Signup /></GuestOnly>} />
          <Route path="/forgot-password" element={<ForgotPassword />} />
          <Route path="/reset-password" element={<ResetPassword />} />
          <Route element={<RequireAuth><Layout /></RequireAuth>}>
            <Route index element={<OverviewPage />} />
            <Route path="review" element={<ReviewPage />} />
            <Route path="documents" element={<DocumentsPage />} />
            <Route path="ask" element={<AskPage />} />
          </Route>
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        <Toaster position="bottom-right" toastOptions={{ className: 'font-sans' }} richColors closeButton />
      </AuthProvider>
    </BrowserRouter>
  )
}
