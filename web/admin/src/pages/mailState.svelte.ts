import { LiveMail } from '../lib/mail/liveMail.svelte'
import type { PageState } from '../session/session.svelte'

export class MailState implements PageState {
  readonly live = new LiveMail()

  enter() {
    return this.live.check()
  }

  leave() {
    this.live.stop()
  }
}
