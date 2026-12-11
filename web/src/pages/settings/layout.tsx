import { NavLink, Outlet } from 'react-router-dom'
import { CreditCard, Palette, UserRound, type LucideIcon } from 'lucide-react'
import { cn } from '@/lib/utils'

const TABS: { to: string; label: string; icon: LucideIcon }[] = [
  { to: 'account', label: 'Account', icon: UserRound },
  { to: 'plan', label: 'Plan', icon: CreditCard },
  { to: 'appearance', label: 'Appearance', icon: Palette },
]

/** Settings: a boxed list of sections beside a boxed page, as in the DataChannel CDC console. */
export function SettingsLayout() {
  return (
    <main className="mx-auto flex w-full max-w-[1080px] flex-col gap-6 p-6">
      <header className="flex flex-col gap-1">
        <h1 className="m-0 text-2xl font-semibold tracking-tight">Settings</h1>
        <p className="m-0 text-[13px] text-muted-foreground">Your haco account, this cluster's plan, and how the console looks.</p>
      </header>
      <hr className="m-0 border-0 border-t border-border" />
      <div className="flex flex-col gap-6 lg:flex-row lg:items-start">
        <nav aria-label="Settings" className="w-full shrink-0 rounded-xl border border-border bg-card p-2 lg:w-56">
          <ul className="m-0 flex list-none gap-1 overflow-x-auto p-0 lg:flex-col">
            {TABS.map(({ to, label, icon: Icon }) => (
              <li key={to} className="shrink-0">
                <NavLink
                  to={to}
                  className={({ isActive }) =>
                    cn(
                      'flex h-9 items-center gap-3 whitespace-nowrap rounded-md px-3 text-sm outline-none transition-colors',
                      'hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring',
                      isActive ? 'bg-muted font-medium text-foreground' : 'text-foreground/80',
                    )
                  }
                >
                  <Icon className="size-4 shrink-0" aria-hidden="true" />
                  {label}
                </NavLink>
              </li>
            ))}
          </ul>
        </nav>
        <div className="min-w-0 flex-1 rounded-xl border border-border bg-card p-6 md:p-8">
          <Outlet />
        </div>
      </div>
    </main>
  )
}
