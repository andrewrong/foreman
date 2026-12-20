import { useEffect, useState } from 'react'

const DESKTOP = '(min-width: 880px)'

// useDesktop is false where matchMedia is missing (jsdom) so the card layout
// is the default.
export function useDesktop(): boolean {
  const mq = () => (typeof window.matchMedia === 'function' ? window.matchMedia(DESKTOP) : null)
  const [on, setOn] = useState(() => mq()?.matches ?? false)
  useEffect(() => {
    const m = mq()
    if (!m) return
    const h = () => setOn(m.matches)
    m.addEventListener('change', h)
    return () => m.removeEventListener('change', h)
  }, [])
  return on
}
