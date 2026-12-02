import { useCallback, useEffect, useState } from 'react'
import { readLocal, writeLocal } from './storage'

// index.html also sets .dark on <html> before first paint.

export type ThemeMode = 'auto' | 'light' | 'dark'
const THEME_KEY = 'ryzen-admin.theme'
const ORDER: ThemeMode[] = ['auto', 'light', 'dark']

function readMode(): ThemeMode {
  const m = readLocal(THEME_KEY)
  return m === 'light' || m === 'dark' ? m : 'auto'
}

function systemDark(): boolean {
  return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches
}

export function useTheme() {
  const [mode, setMode] = useState<ThemeMode>(readMode)
  const [sysDark, setSysDark] = useState(systemDark)

  useEffect(() => {
    const mq = matchMedia('(prefers-color-scheme: dark)')
    const on = () => setSysDark(mq.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [])

  const dark = mode === 'dark' || (mode === 'auto' && sysDark)
  useEffect(() => {
    const root = document.documentElement
    root.classList.toggle('dark', dark)
    root.style.colorScheme = dark ? 'dark' : 'light'
  }, [dark])

  const cycle = useCallback(() => {
    setMode((m) => {
      const next = ORDER[(ORDER.indexOf(m) + 1) % ORDER.length]
      writeLocal(THEME_KEY, next === 'auto' ? null : next)
      return next
    })
  }, [])

  return { mode, dark, cycle }
}
