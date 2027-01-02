import { useEffect, useRef } from 'preact/hooks'

import type { APITokenSecret, Me } from '../api/types'
import { CopyBlock } from './CopyBlock'

/** The one view of a new token, with what an app needs to use it. */
export function TokenSecret({ created, me, onDone }: { created: APITokenSecret; me: Me; onDone: () => void }) {
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => title.current?.focus(), [])

  return (
    <section class="panel setup" aria-labelledby="setup-title">
      <h2 id="setup-title" ref={title} tabIndex={-1}>
        Token for <bdi>{created.token.name}</bdi>
      </h2>
      <p class="warning">Copy it now. It is not shown again once you leave this page.</p>
      <CopyBlock label="Server address" text={me.public_url} />
      <CopyBlock label="Token" text={created.secret} />
      <button type="button" onClick={onDone}>
        I saved the token, hide it
      </button>
    </section>
  )
}
