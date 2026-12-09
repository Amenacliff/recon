// Mirrors the Go API's JSON (platform/internal/{auth,documents,reconciliation}).
// Amounts arrive as JSON numbers; money out is negative.

export type User = { id: string; email: string; name: string | null }
export type Session = { user: User; token: string; expires_at: string }

export type DocType = 'invoice' | 'receipt' | 'bank_statement' | 'unknown'
export type DocStatus = 'uploaded' | 'extracting' | 'extracted' | 'failed'

export type Document = {
  id: string
  filename: string
  content_type: string
  size_bytes: number
  content_hash: string
  doc_type: DocType
  status: DocStatus
  created_at: string
  updated_at: string
  vendor: string | null
  doc_date: string | null
  total: number | null
  currency: string | null
  reference_no: string | null
  confidence: number | null
}

export type LineItem = {
  line_no: number
  description: string | null
  quantity: number | null
  unit_price: number | null
  amount: number | null
}

export type StatementTxn = {
  id: string
  date: string
  amount: number
  counterparty: string | null
  narration: string | null
}

export type Extraction = {
  id: string
  model: string
  prompt_version: string
  created_at: string
  data: Record<string, unknown>
  line_items: LineItem[]
  transactions: StatementTxn[]
}

export type DocumentDetail = Document & { extraction: Extraction | null }
export type UploadResult = Document & { duplicate: boolean }

export type LineState = 'unresolved' | 'proposed' | 'confirmed'

export const DOC_KINDS = ['payment', 'partial_payment', 'duplicate_payment'] as const
export const NO_DOC_KINDS = ['income', 'bank_fee', 'payroll', 'transfer', 'missing_document'] as const
export type MatchKind = (typeof DOC_KINDS)[number] | (typeof NO_DOC_KINDS)[number] | 'credit_applied'

export type DocumentRef = {
  id: string
  filename: string
  type: string
  vendor: string | null
  number: string | null
  date: string | null
  total: number | null
  currency: string | null
}

export type Match = {
  id: string
  kind: MatchKind
  status: 'proposed' | 'confirmed' | 'rejected'
  method: 'agent' | 'manual'
  amount: number | null
  confidence: number | null
  reason: string
  note?: string
  document: DocumentRef | null
  applies_to_document_id: string | null
  related_transaction_id: string | null
}

export type Line = {
  transaction_id: string
  statement_document_id: string
  account: 'bank' | 'card'
  date: string
  amount: number
  currency: string
  description: string
  counterparty: string
  state: LineState
  matches: Match[]
  rejected: Match[]
}

export type OpenInvoice = {
  id: string
  vendor: string | null
  number: string | null
  due: string | null
  currency: string | null
  total: number | null
  open_balance: number | null
}

export type Flag = {
  id: string
  document_id: string
  kind: string
  detail: string
  related_document_id: string | null
  status: 'open' | 'dismissed'
  note?: string
}

export type Run = {
  id: string
  status: 'running' | 'finished' | 'failed' | 'gave_up'
  started_at: string
  finished_at: string | null
  cost_usd: number | null
  summary: string | null
  turns: number
  tool_calls: number
}

export type Summary = {
  lines: number
  confirmed: number
  proposed: number
  unresolved: number
  open_invoices: number
  open_flags: number
}

export type ReconView = {
  summary: Summary
  lines: Line[]
  open_invoices: OpenInvoice[]
  flags: Flag[]
  last_run: Run | null
  next_run_at: string | null
}

export type Allocation = {
  document_id: string
  amount: string // exact decimal, as typed
  applies_to_invoice_id: string | null
}

export type ManualMatch = {
  kind: MatchKind
  allocations: Allocation[]
  related_transaction_id: string | null
  note: string
}

/** A live event from GET /v1/events. */
export type LiveEvent =
  | { type: 'matches' | 'document_flags' | 'recon_runs' | 'documents' | 'jobs'; user_id: string }
  | { type: 'resync' }
  | {
      type: 'agent_step'
      user_id: string
      run_id: string | null
      tool: string
      summary: string
      line_id?: string
      document_ids?: string[]
      error?: boolean
    }
