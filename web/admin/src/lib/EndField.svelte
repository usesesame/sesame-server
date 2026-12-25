<script lang="ts">
  import { minuteValue } from './withheld'

  export let value = ''
  export let limit: number
  export let hint: string

  const opened = Date.now()
</script>

<label class="confirm-field">Ends<input type="datetime-local" bind:value min={minuteValue(opened)} max={minuteValue(opened + limit)} aria-describedby="restriction-end-hint" /></label>
<small id="restriction-end-hint" class="field-hint">{hint}</small>
