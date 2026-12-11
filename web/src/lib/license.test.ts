import { describe, expect, it } from 'vitest'
import { bannerFor, limitLabel, usageOf, type LicenseStatus } from './license'

const base = (over: Partial<LicenseStatus> = {}): LicenseStatus => ({
  enforced: true,
  limits: { state: 'free', reason: 'no key', plan: 'Free', nodes: 3, projects: 2 },
  usage: { nodes: 1, projects: 1 },
  linked: false,
  can_link: true,
  ...over,
})

describe('license helpers', () => {
  it('labels unlimited', () => {
    expect(limitLabel(0)).toBe('∞')
    expect(limitLabel(3)).toBe('3')
  })

  it('reports full and over limits', () => {
    const u = usageOf(base({ usage: { nodes: 4, projects: 2 } }))
    expect(u.nodes).toMatchObject({ full: true, over: true })
    expect(u.projects).toMatchObject({ full: true, over: false })
    expect(usageOf(base({ limits: { state: 'active', plan: 'Pro', nodes: 0, projects: 0 } })).nodes.full).toBe(false)
  })

  it('shows no banner when all is well or limits are off', () => {
    expect(bannerFor(base())).toBeNull()
    expect(bannerFor(base({ enforced: false, usage: { nodes: 9, projects: 9 } }))).toBeNull()
    expect(bannerFor(undefined)).toBeNull()
  })

  it('warns at a free limit', () => {
    expect(bannerFor(base({ usage: { nodes: 3, projects: 0 } }))?.text).toContain('3/3 nodes')
  })

  it('flags grace and failed renewals', () => {
    const grace = bannerFor(base({ limits: { state: 'grace', plan: 'Pro', nodes: 10, projects: 0, expires: '2027-02-12T00:00:00Z', grace_ends: '2027-02-26T00:00:00Z' } }))
    expect(grace).toEqual({ tone: 'bad', text: expect.stringContaining('until 2027-02-26') })
    const failed = bannerFor(base({ linked: true, last_refresh_error: 'timeout', limits: { state: 'active', plan: 'Pro', nodes: 10, projects: 0 } }))
    expect(failed?.text).toBe('License renewal failed: timeout')
  })
})
