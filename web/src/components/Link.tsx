import type { ComponentChildren } from 'preact'

import { navigate } from '../lib/router'

interface Props {
  href: string
  class?: string
  current?: boolean
  'aria-label'?: string
  children: ComponentChildren
}

/** A link to a page of this application. */
export function Link({ href, current, children, ...rest }: Props) {
  return (
    <a
      {...rest}
      href={href}
      aria-current={current ? 'page' : undefined}
      onClick={(e) => {
        // Modified clicks still open a new tab.
        if (e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
          e.preventDefault()
          navigate(href)
        }
      }}
    >
      {children}
    </a>
  )
}
