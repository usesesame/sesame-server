<script lang="ts">
  export let name: string
</script>

<svg class="nav-icon" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
  {#if name === 'overview'}
    <circle cx="12" cy="8" r="3.5" />
    <path d="M5 20c.8-3.3 3.2-5 7-5s6.2 1.7 7 5" />
  {:else if name === 'security'}
    <rect x="5" y="10" width="14" height="10" rx="2" />
    <path d="M8.5 10V7.5a3.5 3.5 0 0 1 7 0V10" />
  {:else if name === 'sessions'}
    <rect x="3" y="4" width="18" height="16" rx="2.5" />
    <path d="M3 8.5h18" />
  {:else if name === 'devices'}
    <rect x="3" y="4.5" width="18" height="12" rx="2" />
    <path d="M8.5 20h7M12 16.5V20" />
  {:else if name === 'billing'}
    <path d="M19 8.5A7.5 7.5 0 0 0 5.7 7M5 3.5v4h4M5 15.5A7.5 7.5 0 0 0 18.3 17M19 20.5v-4h-4" />
  {:else if name === 'notifications'}
    <rect x="3.5" y="5" width="17" height="14" rx="2" />
    <path d="m4.5 7 7.5 5.5L19.5 7" />
  {:else if name === 'activity'}
    <path d="M2.7 12s3.2-5.5 9.3-5.5 9.3 5.5 9.3 5.5-3.2 5.5-9.3 5.5S2.7 12 2.7 12Z" />
    <circle cx="12" cy="12" r="2.4" />
  {:else if name === 'support'}
    <circle cx="12" cy="12" r="8.5" />
    <path d="M9.5 9.5a2.5 2.5 0 1 1 3.5 3.2V14" />
    <circle cx="12" cy="17.2" r=".8" fill="currentColor" stroke="none" />
  {/if}
</svg>
