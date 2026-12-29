import { useEffect, useState } from 'preact/hooks'

import { serverNow, useFleet } from '../stores/fleet'

/** The server's time, renewed every few seconds so that durations keep going. */
export function useNow(): number {
  useFleet((s) => s.offset)
  const [, setTick] = useState(0)
  useEffect(() => {
    const tick = (): void => setTick((n) => n + 1)
    const timer = setInterval(tick, 5000)
    document.addEventListener('visibilitychange', tick)

    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', tick)
    }
  }, [])

  return serverNow()
}
