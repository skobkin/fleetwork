import { useEffect, useState } from 'preact/hooks'

export function navigate(path: string): void {
  history.pushState(null, '', path)
  dispatchEvent(new PopStateEvent('popstate'))
  scrollTo(0, 0)
}

export function usePath(): string {
  const [path, setPath] = useState(location.pathname)
  useEffect(() => {
    const update = (): void => setPath(location.pathname)
    addEventListener('popstate', update)

    return () => removeEventListener('popstate', update)
  }, [])

  return path
}
