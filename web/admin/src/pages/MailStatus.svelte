<script lang="ts">
  import type { LiveMail } from '../lib/mail/liveMail.svelte'
  import { liveMailNews } from '../lib/mail/readings'

  const { live }: { live: LiveMail } = $props()
  const news = $derived((live.report && liveMailNews(live)) ?? [])
</script>

<ul class="mail-status" aria-label="Mail status">
  {#each news as item (item.text)}<li class={item.level}><i class="state {item.level}" aria-hidden="true"></i>{item.text}</li>{/each}
</ul>
