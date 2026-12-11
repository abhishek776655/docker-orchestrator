import { Fragment, useCallback, useEffect, useState } from 'react'
import { Link, NavLink, Outlet, useLocation } from 'react-router-dom'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import { useQuery } from '@tanstack/react-query'
import { Activity, Cable, ChevronRight, LayoutDashboard, Layers, Network, PanelLeft, Server, Settings, Upload, X, type LucideIcon } from 'lucide-react'
import { ErrorBoundary } from '@/components/error-boundary'
import { LicenseBanner } from '@/components/license-banner'
import { NotificationBell } from '@/components/notification-bell'
import { ThemeToggle } from '@/components/theme-toggle'
import { api } from '@/lib/api'
import { crumbsFor } from '@/lib/crumbs'
import { cn } from '@/lib/utils'

// Layout: a tinted sidebar that collapses to icons (Cmd/Ctrl+B, remembered),
// and the page in a rounded panel beside it with a sticky top bar holding
// the sidebar toggle and the breadcrumb trail. Below md the sidebar becomes
// a slide-over opened from the top bar.

interface Item {
  to: string
  label: string
  icon: LucideIcon
  end?: boolean
}

const GROUPS: { title: string; items: Item[] }[] = [
  {
    title: 'Platform',
    items: [
      { to: '/', label: 'Dashboard', icon: LayoutDashboard, end: true },
      { to: '/cluster', label: 'Cluster', icon: Network },
      { to: '/nodes', label: 'Nodes', icon: Server },
      { to: '/projects', label: 'Projects', icon: Layers },
      { to: '/deploy', label: 'Deploy', icon: Upload },
    ],
  },
  {
    title: 'Operate',
    items: [
      { to: '/forwards', label: 'Port forwards', icon: Cable },
      { to: '/events', label: 'Events', icon: Activity },
      { to: '/settings', label: 'Settings', icon: Settings },
    ],
  },
]

const STORE_KEY = 'haco.sidebar'

function readOpen(): boolean {
  try {
    return localStorage.getItem(STORE_KEY) !== 'collapsed'
  } catch {
    return true
  }
}

function useSidebarOpen() {
  const [open, setOpen] = useState(readOpen)
  const set = useCallback((next: boolean) => {
    setOpen(next)
    try {
      localStorage.setItem(STORE_KEY, next ? 'open' : 'collapsed')
    } catch {
      // remembered for this visit only
    }
  }, [])
  return [open, set] as const
}

// Shared by the desktop sidebar (collapsed = icons only) and the mobile slide-over.
function SidebarBody({ collapsed, onNavigate }: { collapsed: boolean; onNavigate?: () => void }) {
  return (
    <div className="flex h-full min-h-0 flex-col gap-2 p-2">
      <Link
        to="/"
        onClick={onNavigate}
        aria-label="haco home"
        className={cn('flex h-12 items-center gap-2.5 rounded-md px-1.5 outline-none focus-visible:ring-2 focus-visible:ring-primary', collapsed && 'justify-center px-0')}
      >
        <span aria-hidden="true" className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary font-mono text-sm font-medium text-primary-foreground">
          h/
        </span>
        {!collapsed && (
          <span className="flex min-w-0 flex-col leading-tight">
            <span className="truncate text-sm font-semibold text-foreground">haco</span>
            <span className="truncate text-xs text-sidebar-foreground">Orchestrator console</span>
          </span>
        )}
      </Link>

      <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto overflow-x-hidden">
        {GROUPS.map((group) => (
          <nav key={group.title} aria-label={group.title} className="flex flex-col gap-1">
            <div
              className={cn(
                'flex h-8 shrink-0 items-center px-2 text-xs font-medium text-sidebar-foreground/80 transition-[margin,opacity] duration-200',
                collapsed && 'pointer-events-none -mt-8 opacity-0',
              )}
            >
              {group.title}
            </div>
            {group.items.map(({ to, label, icon: Icon, end }) => (
              <NavLink
                key={to}
                to={to}
                end={end}
                onClick={onNavigate}
                title={collapsed ? label : undefined}
                aria-label={collapsed ? label : undefined}
                className={({ isActive }) =>
                  cn(
                    'flex h-8 items-center gap-2 overflow-hidden rounded-md px-2 text-sm text-sidebar-foreground outline-none transition-colors',
                    'hover:bg-sidebar-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-primary',
                    isActive && 'bg-sidebar-accent font-medium text-foreground shadow-[0_1px_2px_rgba(24,24,27,0.06)]',
                    collapsed && 'mx-auto size-8 justify-center px-0',
                  )
                }
              >
                <Icon className="size-4 shrink-0" aria-hidden="true" />
                {!collapsed && <span className="truncate">{label}</span>}
              </NavLink>
            ))}
          </nav>
        ))}
      </div>

      <ConnectionStatus collapsed={collapsed} />
    </div>
  )
}

function ConnectionStatus({ collapsed }: { collapsed: boolean }) {
  const nodes = useQuery({ queryKey: ['nodes'], queryFn: api.nodes, refetchInterval: 3000 })
  const up = !nodes.isError
  const dot = <span aria-hidden="true" className={cn('size-2 shrink-0 rounded-full', up ? 'bg-ok' : 'bg-bad')} />
  const text = up ? 'connected' : 'unreachable'
  if (collapsed) {
    return (
      <div role="status" title={`Control plane ${text}`} className="flex h-12 items-center justify-center">
        {dot}
        <span className="sr-only">Control plane {text}</span>
      </div>
    )
  }
  return (
    <div role="status" className="flex h-12 items-center gap-2.5 rounded-md bg-sidebar-accent px-3 shadow-[0_1px_2px_rgba(24,24,27,0.06)]">
      {dot}
      <div className="flex min-w-0 flex-col leading-tight">
        <span className="truncate text-[13px] font-medium text-foreground">Control plane</span>
        <span className="truncate font-mono text-xs text-sidebar-foreground">{text}</span>
      </div>
    </div>
  )
}

function Breadcrumbs() {
  const { pathname } = useLocation()
  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: api.nodes, refetchInterval: 3000 })
  const nodeName = (id: string) => {
    const n = nodesQ.data?.find((x) => x.ID === id)
    return n?.DisplayName || id
  }
  const crumbs = crumbsFor(pathname, nodeName)
  return (
    <nav aria-label="Breadcrumb" className="min-w-0">
      <ol className="m-0 flex min-w-0 list-none items-center gap-1.5 p-0 text-sm text-muted-foreground">
        {crumbs.map((c, i) => (
          <Fragment key={`${c.label}-${i}`}>
            {/* On a phone only the parent and the current page fit. */}
            {i > 0 && <ChevronRight className={cn('size-3.5 shrink-0', i < crumbs.length - 1 && 'max-sm:hidden')} aria-hidden="true" />}
            <li className={cn('min-w-0', i < crumbs.length - 2 && 'max-sm:hidden')}>
              {c.to ? (
                <Link to={c.to} className={cn('block truncate hover:text-foreground', c.mono && 'font-mono text-[13px]')}>
                  {c.label}
                </Link>
              ) : (
                <span aria-current="page" className={cn('block truncate font-medium text-foreground', c.mono && 'font-mono text-[13px]')}>
                  {c.label}
                </span>
              )}
            </li>
          </Fragment>
        ))}
      </ol>
    </nav>
  )
}

export function AppShell() {
  const { pathname } = useLocation()
  const [open, setOpen] = useSidebarOpen()
  const [mobileOpen, setMobileOpen] = useState(false)

  // Cmd/Ctrl+B toggles the sidebar, as in most editors.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() === 'b' && (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey) {
        e.preventDefault()
        if (window.matchMedia('(min-width: 768px)').matches) setOpen(!open)
        else setMobileOpen((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, setOpen])

  // The page scrolls inside the panel, so a new page starts at its top.
  useEffect(() => {
    document.getElementById('app-scroll')?.scrollTo({ top: 0 })
  }, [pathname])

  const toggle = () => {
    if (window.matchMedia('(min-width: 768px)').matches) setOpen(!open)
    else setMobileOpen(true)
  }

  return (
    <div className="flex h-dvh w-full bg-sidebar">
      <aside
        aria-label="Sidebar"
        data-state={open ? 'expanded' : 'collapsed'}
        className={cn('hidden shrink-0 transition-[width] duration-200 ease-linear md:block', open ? 'w-64' : 'w-16')}
      >
        <SidebarBody collapsed={!open} />
      </aside>

      <DialogPrimitive.Root open={mobileOpen} onOpenChange={setMobileOpen}>
        <DialogPrimitive.Portal>
          <DialogPrimitive.Overlay className="fixed inset-0 z-50 bg-black/40 md:hidden" />
          <DialogPrimitive.Content className="fixed inset-y-0 left-0 z-50 w-72 max-w-[85vw] bg-sidebar shadow-xl outline-none md:hidden">
            <DialogPrimitive.Title className="sr-only">Navigation</DialogPrimitive.Title>
            <DialogPrimitive.Description className="sr-only">Pages of the haco console</DialogPrimitive.Description>
            <SidebarBody collapsed={false} onNavigate={() => setMobileOpen(false)} />
            <DialogPrimitive.Close aria-label="Close navigation" className="absolute right-2 top-4 flex size-9 items-center justify-center rounded-md text-sidebar-foreground hover:bg-sidebar-accent">
              <X className="size-4" aria-hidden="true" />
            </DialogPrimitive.Close>
          </DialogPrimitive.Content>
        </DialogPrimitive.Portal>
      </DialogPrimitive.Root>

      <div className="flex min-w-0 flex-1 flex-col md:py-2 md:pr-2">
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden bg-background md:rounded-xl md:border md:border-border md:shadow-panel">
        <div id="app-scroll" className="relative flex min-h-0 flex-1 flex-col overflow-y-auto">
          <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 bg-background/95 px-4 backdrop-blur md:rounded-t-xl md:px-6">
            <button
              type="button"
              onClick={toggle}
              aria-label={open ? 'Collapse sidebar' : 'Expand sidebar'}
              title="Toggle sidebar (Ctrl/⌘ B)"
              className="-ml-1.5 flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <PanelLeft className="size-4" aria-hidden="true" />
            </button>
            <span aria-hidden="true" className="mr-1 h-4 w-px shrink-0 bg-border" />
            <Breadcrumbs />
            <div className="ml-auto flex shrink-0 items-center gap-1">
              <ThemeToggle />
              <NotificationBell />
            </div>
          </header>
          <LicenseBanner />
          {/* A block box, so pages that centre themselves with mx-auto keep their full width. */}
          <div className="w-full flex-1">
            <ErrorBoundary resetKey={pathname}>
              <Outlet />
            </ErrorBoundary>
          </div>
        </div>
        {/* Docked panels (the shell) render here, under the page, like an editor's bottom panel. */}
        <div id="app-bottom-dock" className="shrink-0 empty:hidden" />
        </div>
      </div>
    </div>
  )
}
