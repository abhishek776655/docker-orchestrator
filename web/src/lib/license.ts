// Licensing in the console: the control plane's license status, its
// actions, and the pure helpers the License page and banner share.
// Mirrors controlplane.LicenseStatus (controlplane/license.go).

export type LicenseState = 'active' | 'grace' | 'free' | 'unlimited'

export interface LicenseLimits {
  state: LicenseState
  reason?: string // why free: "no key", "invalid", "wrong cluster", "expired"
  plan: string
  account?: string
  nodes: number // 0 = unlimited
  projects: number // 0 = unlimited
  expires?: string
  grace_ends?: string
}

export interface LinkProgress {
  state: 'pending' | 'approved' | 'denied' | 'expired' | 'error'
  user_code?: string
  verify_url?: string
  error?: string
  expires?: string
}

export interface LicenseStatus {
  enforced: boolean
  cluster_id?: string
  limits: LicenseLimits
  usage: { nodes: number; projects: number }
  license_id?: string
  key_error?: string
  linked: boolean
  account?: string
  linked_at?: string
  last_refresh_at?: string
  last_refresh_error?: string
  subscription?: string
  clock_warning?: string
  link?: LinkProgress
  can_link: boolean
  upgrade_url?: string
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    let detail = res.statusText
    try {
      const b = (await res.json()) as { error?: string }
      if (b.error) detail = b.error
    } catch {
      // not JSON
    }
    throw new Error(detail)
  }
  return (await res.json()) as T
}

export const licenseApi = {
  status: () => call<LicenseStatus>('GET', '/v1/admin/license'),
  setKey: (key: string) => call<LicenseStatus>('POST', '/v1/admin/license/key', { key }),
  clearKey: () => call<LicenseStatus>('DELETE', '/v1/admin/license'),
  link: (clusterName = '') => call<LinkProgress>('POST', '/v1/admin/license/link', { cluster_name: clusterName }),
  unlink: () => call<LicenseStatus>('DELETE', '/v1/admin/license/link'),
  refresh: () => call<LicenseStatus>('POST', '/v1/admin/license/refresh', {}),
}

export const limitLabel = (n: number) => (n === 0 ? '∞' : String(n))

export const shortDate = (iso?: string) => (iso ? iso.slice(0, 10) : '')

/** How full each limit is: used, the limit, and whether it is reached. */
export function usageOf(st: LicenseStatus) {
  const one = (used: number, max: number) => ({ used, max, full: max > 0 && used >= max, over: max > 0 && used > max })
  return { nodes: one(st.usage.nodes, st.limits.nodes), projects: one(st.usage.projects, st.limits.projects) }
}

export interface Banner {
  tone: 'warn' | 'bad'
  text: string
}

/** The one-line notice shown across the console, or null when all is well. */
export function bannerFor(st: LicenseStatus | undefined): Banner | null {
  if (!st || !st.enforced) return null
  const l = st.limits
  if (l.state === 'grace') {
    return { tone: 'bad', text: `Your ${l.plan} license expired on ${shortDate(l.expires)}. Its limits apply until ${shortDate(l.grace_ends)}, then the free plan's.` }
  }
  if (l.state === 'free' && l.reason === 'expired') {
    return { tone: 'warn', text: `Your license expired on ${shortDate(l.expires)}; the free plan's limits apply. Running services are not affected.` }
  }
  if (st.linked && st.last_refresh_error) {
    return { tone: 'warn', text: `License renewal failed: ${st.last_refresh_error}` }
  }
  if (st.subscription === 'inactive') {
    return { tone: 'warn', text: `Your subscription is inactive. The current key runs out on ${shortDate(l.expires)}.` }
  }
  if (l.state === 'free') {
    const u = usageOf(st)
    const full = [u.nodes.full && `${u.nodes.used}/${u.nodes.max} nodes`, u.projects.full && `${u.projects.used}/${u.projects.max} projects`].filter(Boolean)
    if (full.length) return { tone: 'warn', text: `Free plan limit reached (${full.join(', ')}). New nodes or projects will be refused.` }
  }
  return null
}
