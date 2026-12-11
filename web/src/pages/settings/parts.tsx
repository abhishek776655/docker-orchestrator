import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { limitLabel } from '@/lib/license'

/** A settings page's title and one-line description, with a rule under it. */
export function PageHead({ title, children }: { title: string; children: ReactNode }) {
  return (
    <header className="flex flex-col gap-1 border-b border-border pb-5">
      <h2 className="m-0 text-lg font-semibold">{title}</h2>
      <p className="m-0 text-sm text-muted-foreground">{children}</p>
    </header>
  )
}

/** One titled block of a settings page. */
export function Section({ title, description, children, className }: { title: string; description?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cn('flex flex-col gap-4', className)}>
      <div className="flex flex-col gap-0.5">
        <h3 className="m-0 font-sans text-sm font-semibold">{title}</h3>
        {description && <p className="m-0 text-[13px] text-muted-foreground">{description}</p>}
      </div>
      {children}
    </section>
  )
}

export function Rows({ children }: { children: ReactNode }) {
  return <dl className="m-0 divide-y divide-border rounded-lg border border-border">{children}</dl>
}

export function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 px-4 py-2.5 text-sm">
      <dt className="shrink-0 whitespace-nowrap text-muted-foreground">{label}</dt>
      <dd className="m-0 min-w-0 truncate text-right">{children}</dd>
    </div>
  )
}

export function UsageRow({ label, used, max }: { label: string; used: number; max: number }) {
  const pct = max === 0 ? 0 : Math.min(100, (used / max) * 100)
  const full = max > 0 && used >= max
  const left = max === 0 ? 'No limit' : full ? 'Limit reached: new ones are refused' : `${max - used} more allowed`
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-baseline justify-between text-sm">
        <span className="font-medium">{label}</span>
        <span className={cn('font-mono text-[13px]', full ? 'text-warn-fg' : 'text-muted-foreground')}>
          {used} / {limitLabel(max)}
        </span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={max || undefined}
        aria-valuenow={used}
        className="h-1.5 overflow-hidden rounded-full bg-muted"
      >
        {max > 0 && <div className={cn('h-full rounded-full', full ? 'bg-warn' : 'bg-primary')} style={{ width: `${pct}%` }} />}
      </div>
      <span className={cn('text-xs', full ? 'text-warn-fg' : 'text-muted-foreground')}>{left}</span>
    </div>
  )
}

export function Notice({ tone, children }: { tone: 'warn' | 'bad'; children: ReactNode }) {
  return (
    <p
      role={tone === 'bad' ? 'alert' : 'status'}
      className={cn(
        'm-0 rounded-lg border px-3.5 py-2.5 text-[13px]',
        tone === 'bad' ? 'border-bad/30 bg-bad-soft text-bad-fg' : 'border-warn/30 bg-warn-soft text-warn-fg',
      )}
    >
      {children}
    </p>
  )
}
