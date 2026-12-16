<script lang="ts">
  import { newRequestPath } from './support'
  import type { AccountStatement } from './api'

  export let statement: AccountStatement
</script>

<div class="statement" role="alert">
  <p class="statement-title">This account is suspended</p>
  <p class="statement-subject">{statement.subject}</p>
  <p class="statement-body">{statement.body}</p>
  <p class="statement-help">To appeal, <a href={newRequestPath('account')}>contact support</a>.</p>
</div>
