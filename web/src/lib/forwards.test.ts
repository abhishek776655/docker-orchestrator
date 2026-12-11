import { describe, expect, it } from 'vitest'
import type { PortForward } from '@/lib/api'
import { forwardError, forwardKey, withoutKeys, withStopped } from '@/lib/forwards'

const fwd = (service: string, port: number, local_port = port): PortForward => ({
  id: `${service}-${port}`,
  project: 'shop',
  service,
  port,
  local_port,
  address: `127.0.0.1:${local_port}`,
  started_at: '2026-12-11T10:00:00Z',
  connections: 0,
})

describe('stopped forwards', () => {
  it('keys a forward by project, service and container port', () => {
    expect(forwardKey(fwd('db', 5432, 15432))).toBe('shop/db:5432')
  })

  it('puts the newest first and keeps its local port', () => {
    const now = new Date('2026-12-11T12:00:00Z')
    const list = withStopped(withStopped([], fwd('db', 5432, 15432), now), fwd('api', 8080), now)
    expect(list.map(forwardKey)).toEqual(['shop/api:8080', 'shop/db:5432'])
    expect(list[1]).toMatchObject({ local_port: 15432, stopped_at: now.toISOString() })
  })

  it('replaces an older entry for the same target', () => {
    const list = withStopped(withStopped([], fwd('db', 5432, 1)), fwd('db', 5432, 2))
    expect(list).toHaveLength(1)
    expect(list[0].local_port).toBe(2)
  })

  it('keeps at most 20', () => {
    let list = withStopped([], fwd('s0', 1))
    for (let i = 1; i < 30; i++) list = withStopped(list, fwd(`s${i}`, 1))
    expect(list).toHaveLength(20)
    expect(list[0].service).toBe('s29')
  })

  it('drops entries that run again', () => {
    const list = withStopped(withStopped([], fwd('db', 5432)), fwd('api', 8080))
    expect(withoutKeys(list, ['shop/db:5432']).map(forwardKey)).toEqual(['shop/api:8080'])
  })
})

describe('forwardError', () => {
  it('explains a taken port', () => {
    expect(forwardError(new Error('409 port 8080 is in use'))).toMatch(/local port is taken/)
  })
  it('spots an outdated control plane', () => {
    expect(forwardError(new Error('404 404 page not found'))).toMatch(/older than this console/)
  })
})
