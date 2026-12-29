import type { SocketLike } from '../api/ws'

/** A WebSocket the test drives. */
export class FakeSocket implements SocketLike {
  static all: FakeSocket[] = []

  onmessage: ((e: { data: unknown }) => void) | null = null
  onclose: (() => void) | null = null
  closed = false

  constructor(readonly url: string) {
    FakeSocket.all.push(this)
  }

  static get last(): FakeSocket {
    return FakeSocket.all.at(-1)!
  }

  send(message: unknown): void {
    this.onmessage?.({ data: JSON.stringify(message) })
  }

  drop(): void {
    this.closed = true
    this.onclose?.()
  }

  close(): void {
    this.closed = true
  }
}
