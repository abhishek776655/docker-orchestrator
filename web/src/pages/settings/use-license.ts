import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { licenseApi, type LicenseStatus } from '@/lib/license'

/** The license status and its actions, shared by the Account and Plan pages. */
export function useLicense() {
  const qc = useQueryClient()
  const q = useQuery({
    queryKey: ['license'],
    queryFn: licenseApi.status,
    // Poll fast while a link waits for approval on the account site.
    refetchInterval: (query) => (query.state.data?.link?.state === 'pending' ? 2000 : 15000),
  })
  const [error, setError] = useState('')
  const done = (st?: LicenseStatus) => {
    setError('')
    if (st) qc.setQueryData(['license'], st)
    void qc.invalidateQueries({ queryKey: ['license'] })
  }
  const fail = (e: unknown) => setError(e instanceof Error ? e.message : String(e))
  return {
    q,
    st: q.data,
    error,
    link: useMutation({
      mutationFn: () => licenseApi.link(),
      onSuccess: (p) => {
        done()
        if (p.verify_url) window.open(p.verify_url, '_blank', 'noopener')
      },
      onError: fail,
    }),
    unlink: useMutation({ mutationFn: licenseApi.unlink, onSuccess: done, onError: fail }),
    refresh: useMutation({ mutationFn: licenseApi.refresh, onSuccess: done, onError: fail }),
    setKey: useMutation({ mutationFn: (key: string) => licenseApi.setKey(key), onSuccess: done, onError: fail }),
    clearKey: useMutation({ mutationFn: licenseApi.clearKey, onSuccess: done, onError: fail }),
  }
}

/** The account site's address, taken from the upgrade link the control plane reports. */
export function accountSite(st: LicenseStatus | undefined): string | undefined {
  if (!st?.upgrade_url) return undefined
  try {
    return new URL(st.upgrade_url).origin
  } catch {
    return undefined
  }
}
