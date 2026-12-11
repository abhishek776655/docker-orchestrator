// Light, dark, or follow the operating system. The choice is kept in
// localStorage; index.html applies it before the first paint so the page
// does not flash light on a dark setting.
import { useCallback, useEffect, useState } from 'react'

export type ThemePref = 'light' | 'dark' | 'system'
export type Theme = 'light' | 'dark'

export const THEME_KEY = 'haco.theme'

export function parseTheme(v: string | null | undefined): ThemePref {
  return v === 'light' || v === 'dark' || v === 'system' ? v : 'system'
}

export function resolveTheme(pref: ThemePref, systemDark: boolean): Theme {
  if (pref === 'system') return systemDark ? 'dark' : 'light'
  return pref
}

const query = () => window.matchMedia('(prefers-color-scheme: dark)')

function readPref(): ThemePref {
  try {
    return parseTheme(localStorage.getItem(THEME_KEY))
  } catch {
    return 'system'
  }
}

function apply(theme: Theme) {
  const root = document.documentElement
  root.classList.toggle('dark', theme === 'dark')
  root.style.colorScheme = theme
}

/** The saved choice, what it resolves to now, and a setter that saves it. */
export function useTheme() {
  const [pref, setPrefState] = useState<ThemePref>(readPref)
  const [systemDark, setSystemDark] = useState(() => query().matches)

  useEffect(() => {
    const mq = query()
    const on = (e: MediaQueryListEvent) => setSystemDark(e.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [])

  // Another tab changed the setting.
  useEffect(() => {
    const on = (e: StorageEvent) => {
      if (e.key === THEME_KEY) setPrefState(parseTheme(e.newValue))
    }
    window.addEventListener('storage', on)
    return () => window.removeEventListener('storage', on)
  }, [])

  const theme = resolveTheme(pref, systemDark)
  useEffect(() => apply(theme), [theme])

  const setPref = useCallback((next: ThemePref) => {
    setPrefState(next)
    try {
      localStorage.setItem(THEME_KEY, next)
    } catch {
      // kept for this visit only
    }
    window.dispatchEvent(new CustomEvent('haco-theme', { detail: next }))
  }, [])

  // Keep every useTheme in this tab in step (top bar and Appearance page).
  useEffect(() => {
    const on = (e: Event) => setPrefState((e as CustomEvent<ThemePref>).detail)
    window.addEventListener('haco-theme', on)
    return () => window.removeEventListener('haco-theme', on)
  }, [])

  return { pref, theme, setPref }
}
