<script lang="ts">
  export let kind: 'browser' | 'computer' | 'phone' | 'vault'
</script>

<svg class="row-icon" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false" data-kind={kind}>
  {#if kind === 'phone'}
    <rect x="7" y="2.75" width="10" height="18.5" rx="2.25" />
    <path d="M11 18.25h2" />
  {:else if kind === 'browser'}
    <rect x="3" y="4.5" width="18" height="15" rx="2.25" />
    <path d="M3 9h18M6.25 6.75h.01M8.75 6.75h.01" />
  {:else if kind === 'vault'}
    <path d="M12 3 5 5.75v5.5c0 4.4 2.9 8 7 9.75 4.1-1.75 7-5.35 7-9.75v-5.5L12 3Z" />
    <path d="M12 10.25v3.5" />
  {:else}
    <rect x="4.5" y="4.75" width="15" height="10.5" rx="1.75" />
    <path d="M2.5 18.75h19" />
  {/if}
</svg>
