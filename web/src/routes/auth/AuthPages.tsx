import { Loader2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router'
import { api } from '@/api/client'
import { useAuth } from '@/auth/context'
import { Logo } from '@/components/Layout'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/input'

function Shell({ title, subtitle, children }: { title: string; subtitle?: string; children: React.ReactNode }) {
  return (
    <div className="flex min-h-dvh flex-col bg-canvas px-6">
      <header className="mx-auto flex h-16 w-full max-w-[1440px] items-center">
        <Logo />
      </header>
      <main className="flex flex-1 items-start justify-center pt-[12vh] pb-16">
        <div className="w-full max-w-sm">
          <h1 className="text-title font-medium">{title}</h1>
          {subtitle && <p className="mt-2 text-sm text-ink-soft">{subtitle}</p>}
          <div className="mt-8">{children}</div>
        </div>
      </main>
      <footer className="mx-auto w-full max-w-sm pb-8 text-xs text-ink-faint">
        Recon matches each bank line to its invoice or receipt. Nothing is final until you confirm it.
      </footer>
    </div>
  )
}

function useSubmit() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    try {
      await fn()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Something went wrong')
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, run }
}

function ErrorText({ error }: { error: string | null }) {
  if (!error) return null
  return <p role="alert" className="rounded-lg bg-flag-soft px-3 py-2 text-sm text-flag">{error}</p>
}

export function Login() {
  const { login } = useAuth()
  const navigate = useNavigate()
  const from = (useLocation().state as { from?: string } | null)?.from ?? '/'
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const { busy, error, run } = useSubmit()
  return (
    <Shell title="Sign in">
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          run(async () => {
            await login(email, password)
            navigate(from, { replace: true })
          })
        }}
      >
        <Field label="Email">
          <Input type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus />
        </Field>
        <Field label="Password">
          <Input type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <ErrorText error={error} />
        <Button variant="primary" size="lg" className="w-full" disabled={busy}>
          {busy ? <Loader2 className="animate-spin" /> : 'Sign in'}
        </Button>
        <div className="flex justify-between pt-1 text-sm">
          <Link to="/forgot-password" className="text-ink-soft hover:text-ink">Forgot password?</Link>
          <Link to="/signup" className="text-accent hover:text-accent-strong">Create an account</Link>
        </div>
      </form>
    </Shell>
  )
}

export function Signup() {
  const { signup } = useAuth()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const { busy, error, run } = useSubmit()
  return (
    <Shell title="Create an account" subtitle="Next you upload a bank statement and the invoices that go with it">
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          run(async () => {
            await signup(email, password, name)
            navigate('/documents', { replace: true })
          })
        }}
      >
        <Field label="Your name">
          <Input autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        </Field>
        <Field label="Email">
          <Input type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
        </Field>
        <Field label="Password" hint="At least 8 characters">
          <Input type="password" autoComplete="new-password" required minLength={8} value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <ErrorText error={error} />
        <Button variant="primary" size="lg" className="w-full" disabled={busy}>
          {busy ? <Loader2 className="animate-spin" /> : 'Create account'}
        </Button>
        <p className="pt-1 text-center text-sm text-ink-soft">
          Already have one? <Link to="/login" className="text-accent hover:text-accent-strong">Sign in</Link>
        </p>
      </form>
    </Shell>
  )
}

export function ForgotPassword() {
  const [email, setEmail] = useState('')
  const [sent, setSent] = useState<string | null>(null)
  const { busy, error, run } = useSubmit()
  return (
    <Shell title="Reset your password" subtitle="We'll email you a link to choose a new one">
      {sent ? (
        <div className="space-y-4">
          <p className="rounded-lg bg-raised px-3 py-2.5 text-sm text-ink-soft">{sent}</p>
          <Link to="/login" className="text-sm text-accent">Back to sign in</Link>
        </div>
      ) : (
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            run(async () => setSent((await api.forgotPassword(email)).message))
          }}
        >
          <Field label="Email">
            <Input type="email" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus />
          </Field>
          <ErrorText error={error} />
          <Button variant="primary" size="lg" className="w-full" disabled={busy}>
            {busy ? <Loader2 className="animate-spin" /> : 'Send reset link'}
          </Button>
          <Link to="/login" className="block text-center text-sm text-ink-soft hover:text-ink">Back to sign in</Link>
        </form>
      )}
    </Shell>
  )
}

export function ResetPassword() {
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const [password, setPassword] = useState('')
  const { busy, error, run } = useSubmit()
  const token = params.get('token') ?? ''
  return (
    <Shell title="Choose a new password">
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          run(async () => {
            await api.resetPassword(token, password)
            navigate('/login', { replace: true })
          })
        }}
      >
        <Field label="New password" hint="At least 8 characters">
          <Input type="password" autoComplete="new-password" required minLength={8} value={password} onChange={(e) => setPassword(e.target.value)} autoFocus />
        </Field>
        <ErrorText error={token ? error : 'This link is missing its token. Ask for a new one'} />
        <Button variant="primary" size="lg" className="w-full" disabled={busy || !token}>
          {busy ? <Loader2 className="animate-spin" /> : 'Set password'}
        </Button>
      </form>
    </Shell>
  )
}
