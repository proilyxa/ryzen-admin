import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { DICT, type DictKey, type Lang } from './dict'
import { readLocal, writeLocal } from './storage'

const LANG_KEY = 'ryzen-admin.lang'

export type Params = Record<string, string | number>
export type T = (key: DictKey, params?: Params) => string

export function translate(lang: Lang, key: DictKey, params?: Params): string {
  let s: string = DICT[lang][key] ?? DICT.ru[key] ?? key
  if (params) {
    s = s.replace(/\{(\w+)\}/g, (m, k: string) => (params[k] !== undefined ? String(params[k]) : m))
  }
  return s
}

interface I18n {
  lang: Lang
  setLang: (lang: Lang) => void
  t: T
  locale: string
}

const Ctx = createContext<I18n | null>(null)

export function I18nProvider({ children }: { children: ReactNode }) {
  // Language lives on the server; localStorage is only a cache to avoid flashing Russian.
  const [lang, setLangState] = useState<Lang>(() => (readLocal(LANG_KEY) === 'en' ? 'en' : 'ru'))
  const setLang = useCallback((next: Lang) => {
    const l: Lang = next === 'en' ? 'en' : 'ru'
    writeLocal(LANG_KEY, l)
    setLangState(l)
  }, [])
  useEffect(() => {
    document.documentElement.lang = lang
  }, [lang])
  const value = useMemo<I18n>(
    () => ({
      lang,
      setLang,
      t: (key, params) => translate(lang, key, params),
      locale: lang === 'en' ? 'en-GB' : 'ru-RU',
    }),
    [lang, setLang],
  )
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useI18n(): I18n {
  const v = useContext(Ctx)
  if (!v) throw new Error('useI18n outside I18nProvider')
  return v
}
