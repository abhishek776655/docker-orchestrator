import { describe, expect, it } from 'vitest'
import { crumbsFor } from './crumbs'

describe('crumbsFor', () => {
  it('names the section, linking every crumb but the page itself', () => {
    expect(crumbsFor('/')).toEqual([{ label: 'Dashboard' }])
    expect(crumbsFor('/events')).toEqual([{ label: 'Events' }])
  })

  it('walks down to a service', () => {
    expect(crumbsFor('/projects/shop/services/db')).toEqual([
      { label: 'Projects', to: '/projects' },
      { label: 'shop', to: '/projects/shop', mono: true },
      { label: 'db', mono: true },
    ])
  })

  it('shows a node by its display name', () => {
    expect(crumbsFor('/nodes/abhisheks-mac-7904', (id) => (id === 'abhisheks-mac-7904' ? 'Mac mini' : id))).toEqual([
      { label: 'Nodes', to: '/nodes' },
      { label: 'Mac mini', mono: true },
    ])
  })

  it('decodes and re-encodes names', () => {
    expect(crumbsFor('/projects/my%20app')[1]).toEqual({ label: 'my app', mono: true })
  })

  it('names settings sections', () => {
    expect(crumbsFor('/settings/plan')).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'Plan' }])
    expect(crumbsFor('/settings')).toEqual([{ label: 'Settings' }])
  })
})
