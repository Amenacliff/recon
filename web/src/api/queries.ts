import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, ApiError, isStale } from './client'
import type { ManualMatch } from './types'

export const useRecon = () => useQuery({ queryKey: ['recon'], queryFn: api.reconciliation })
export const useDocuments = () => useQuery({ queryKey: ['documents'], queryFn: api.documents })
export const useDocument = (id: string | null) =>
  useQuery({ queryKey: ['document', id], queryFn: () => api.document(id!), enabled: !!id })

/** A review action: refetch afterwards, and explain a stale view kindly. */
function useReviewMutation<V>(fn: (v: V) => Promise<unknown>, success?: (v: V) => string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: (_d, v) => {
      if (success) toast.success(success(v))
    },
    onError: (e) => {
      // A refused manual match is explained inside its dialog instead.
      if (e instanceof ApiError && e.code === 'invalid_request') return
      if (isStale(e)) toast.warning('This changed since you loaded it', { description: 'Showing the latest now.' })
      else toast.error(e instanceof Error ? e.message : 'Something went wrong')
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ['recon'] }),
  })
}

export const useConfirm = () =>
  useReviewMutation(
    (v: { matchIds: string[]; lines: number }) => api.confirm(v.matchIds),
    (v) => (v.lines === 1 ? 'Line confirmed' : `${v.lines} lines confirmed`),
  )
export const useReject = () =>
  useReviewMutation(
    (v: { lineId: string; note: string }) => api.reject(v.lineId, v.note),
    () => 'Rejected. The agent will take another look in about a minute.',
  )
export const useReset = () =>
  useReviewMutation((lineId: string) => api.reset(lineId), () => 'Undone. The agent will look at it again.')
export const useManualMatch = () =>
  useReviewMutation((v: { lineId: string; match: ManualMatch }) => api.match(v.lineId, v.match), () => 'Matched')
export const useDismissFlag = () =>
  useReviewMutation((v: { flagId: string; note: string }) => api.dismissFlag(v.flagId, v.note), () => 'Flag dismissed')
export const useReopenFlag = () => useReviewMutation((flagId: string) => api.reopenFlag(flagId), () => 'Flag reopened')
