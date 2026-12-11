import { Monitor, Moon, Sun, type LucideIcon } from 'lucide-react'
import { useTheme, type ThemePref } from '@/lib/theme'
import { cn } from '@/lib/utils'
import { PageHead, Section } from './parts'

const CHOICES: { value: ThemePref; label: string; icon: LucideIcon }[] = [
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
  { value: 'system', label: 'System', icon: Monitor },
]

/** A small picture of the console in one theme. */
function Preview({ dark }: { dark: boolean }) {
  const c = dark
    ? { frame: '#111113', panel: '#18181b', card: '#1f1f23', line: '#3f3f46', text: '#a1a1aa' }
    : { frame: '#f4f3f0', panel: '#fafafa', card: '#ffffff', line: '#e4e4e7', text: '#a1a1aa' }
  return (
    <div aria-hidden="true" className="flex h-24 gap-1.5 rounded-md p-1.5" style={{ background: c.frame }}>
      <div className="flex w-1/4 flex-col gap-1 pt-1">
        {[70, 90, 60].map((w) => (
          <span key={w} className="h-1.5 rounded-full" style={{ width: `${w}%`, background: c.line }} />
        ))}
      </div>
      <div className="flex flex-1 flex-col gap-1.5 rounded p-1.5" style={{ background: c.panel }}>
        <span className="h-2 w-1/2 rounded-full" style={{ background: c.text }} />
        <div className="flex flex-1 gap-1.5">
          <span className="flex-1 rounded border" style={{ background: c.card, borderColor: c.line }} />
          <span className="flex-1 rounded border" style={{ background: c.card, borderColor: c.line }} />
        </div>
      </div>
    </div>
  )
}

/** Settings > Appearance: light, dark, or follow the operating system. */
export function AppearanceSettings() {
  const { pref, theme, setPref } = useTheme()
  return (
    <div className="flex flex-col gap-8">
      <PageHead title="Appearance">How the console looks in this browser.</PageHead>
      <Section title="Theme" description={pref === 'system' ? `Following your system, currently ${theme}.` : 'Saved in this browser.'}>
        <div role="radiogroup" aria-label="Theme" className="grid gap-3 sm:grid-cols-3">
          {CHOICES.map(({ value, label, icon: Icon }) => {
            const on = pref === value
            return (
              <button
                key={value}
                type="button"
                role="radio"
                aria-checked={on}
                onClick={() => setPref(value)}
                className={cn(
                  'flex flex-col gap-2.5 rounded-lg border p-2 text-left outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring',
                  on ? 'border-foreground ring-1 ring-foreground' : 'border-border hover:border-input',
                )}
              >
                {value === 'system' ? (
                  <div className="grid grid-cols-2 overflow-hidden rounded-md">
                    <div className="[&>div]:rounded-none"><Preview dark={false} /></div>
                    <div className="[&>div]:rounded-none"><Preview dark /></div>
                  </div>
                ) : (
                  <Preview dark={value === 'dark'} />
                )}
                <span className="flex items-center gap-2 px-1 pb-0.5 text-sm font-medium">
                  <Icon className="size-4" aria-hidden="true" /> {label}
                </span>
              </button>
            )
          })}
        </div>
      </Section>
    </div>
  )
}
