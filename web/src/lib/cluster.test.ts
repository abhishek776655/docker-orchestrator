import { describe, expect, it } from 'vitest'
import type { ApiNode, ApiWorkload } from './api'
import { deriveNodes, deriveProjects, offlineHint } from './cluster'

function wl(project: string, service: string, desired: 'running' | 'stopped', status: string): ApiWorkload {
  return {
    Project: project,
    Service: service,
    Revision: 'latest',
    Image: '',
    Resources: { CPUMillis: 0, MemoryBytes: 0 },
    DesiredState: desired,
    Status: status,
    StatusReason: '',
    NodeID: 'n',
  }
}

describe('deriveProjects', () => {
  it('keeps fully stopped projects visible so they can be found and removed', () => {
    const projects = deriveProjects([
      wl('cancel', 'api', 'running', 'ready'),
      wl('dockerizelocalhost', 'api', 'stopped', 'stopped'),
      wl('dockerizelocalhost', 'db', 'stopped', 'stopped'),
    ])
    expect(projects.map((p) => p.name)).toEqual(['cancel', 'dockerizelocalhost'])
    expect(projects[1].statusCounts).toEqual([{ status: 'stopped', count: 2 }])
  })
})

function node(over: Partial<ApiNode> & { labels?: Record<string, string> }): ApiNode {
  const { labels, ...rest } = over
  return {
    ID: 'n1',
    Address: '10.0.0.2',
    Architecture: 'arm64',
    Labels: labels ?? {},
    Capabilities: null,
    Allocatable: { CPUMillis: 4000, MemoryBytes: 8 * 1024 ** 3 },
    Availability: 'available',
    DisabledByAdmin: false,
    HeartbeatAt: new Date().toISOString(),
    GPUs: null,
    Thermal: { Known: false, TemperatureC: 0, Throttling: false },
    CachedImages: null,
    ...rest,
  }
}

describe('node reliability', () => {
  it('follows the agent report when the operator set nothing', () => {
    const [laptop, desktop] = deriveNodes([node({ labels: { 'haco.io/form-factor': 'laptop' } }), node({ ID: 'n2' })], [])
    expect(laptop.reliability).toBe('auto')
    expect(laptop.isLaptop).toBe(true)
    expect(desktop.isLaptop).toBe(false)
  })

  it('lets the operator override the report either way', () => {
    const [forcedOn, forcedLaptop] = deriveNodes(
      [node({ Reliability: 'always-on', labels: { 'haco.io/form-factor': 'laptop' } }), node({ ID: 'n2', Reliability: 'laptop' })],
      [],
    )
    expect(forcedOn.isLaptop).toBe(false)
    expect(forcedLaptop.isLaptop).toBe(true)
  })

  it('flags only an unreachable laptop as possibly asleep', () => {
    const stale = { Availability: 'unavailable' as const }
    const [asleep, serverDown, laptopUp] = deriveNodes(
      [node({ ...stale, Reliability: 'laptop' }), node({ ID: 'n2', ...stale }), node({ ID: 'n3', Reliability: 'laptop' })],
      [],
    )
    expect(asleep.maybeAsleep).toBe(true)
    expect(serverDown.maybeAsleep).toBe(false)
    expect(laptopUp.maybeAsleep).toBe(false)
    expect(offlineHint(asleep)).toContain('asleep')
    expect(offlineHint(serverDown)).not.toContain('asleep')
  })

  it('never calls the control-plane host asleep: its agent is the control plane', () => {
    const [host] = deriveNodes([node({ Availability: 'unavailable', Reliability: 'laptop', labels: { 'haco.io/role': 'host' } })], [])
    expect(host.maybeAsleep).toBe(false)
  })
})
