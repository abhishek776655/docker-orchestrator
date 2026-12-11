export interface Crumb {
  label: string
  to?: string // absent on the last crumb, the page itself
  mono?: boolean // a name from the cluster (project, service, node), shown in mono
}

const SECTIONS: Record<string, string> = {
  '': 'Dashboard',
  cluster: 'Cluster',
  nodes: 'Nodes',
  projects: 'Projects',
  deploy: 'Deploy',
  events: 'Events',
  forwards: 'Port forwards',
  settings: 'Settings',
}

const SETTINGS: Record<string, string> = { account: 'Account', plan: 'Plan', appearance: 'Appearance' }

/**
 * The top bar's trail for a path, e.g. /projects/shop/services/db gives
 * Projects > shop > db. nodeName turns a node ID into its display name.
 */
export function crumbsFor(pathname: string, nodeName: (id: string) => string = (id) => id): Crumb[] {
  const parts = pathname.split('/').filter(Boolean).map(decodeURIComponent)
  const section = parts[0] ?? ''
  const out: Crumb[] = [{ label: SECTIONS[section] ?? 'haco', to: '/' + (section ? encodeURIComponent(section) : '') }]
  if (section === 'projects' && parts[1]) {
    out.push({ label: parts[1], to: `/projects/${encodeURIComponent(parts[1])}`, mono: true })
    if (parts[2] === 'services' && parts[3]) out.push({ label: parts[3], mono: true })
  } else if (section === 'settings' && parts[1]) {
    out.push({ label: SETTINGS[parts[1]] ?? parts[1] })
  } else if (section === 'nodes' && parts[1]) {
    out.push({ label: nodeName(parts[1]), mono: true })
  }
  delete out[out.length - 1].to
  return out
}
