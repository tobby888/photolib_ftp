<script>
  import { onDestroy } from 'svelte'
  import { Check, Copy } from '@lucide/svelte'

  let { value, label } = $props()
  let feedback = $state('')
  let timeout

  async function copy() {
    clearTimeout(timeout)
    try {
      await navigator.clipboard.writeText(String(value))
      feedback = '已复制'
    } catch {
      feedback = '请手动复制'
    }
    timeout = setTimeout(() => feedback = '', 2200)
  }
  onDestroy(() => clearTimeout(timeout))
</script>

<div class="copy">
  <span class="value">{value}</span>
  <button type="button" class="icon-button" title={'复制' + label} aria-label={'复制' + label} onclick={copy}>
    {#if feedback === '已复制'}<Check size={16} />{:else}<Copy size={15} />{/if}
  </button>
  <span class="feedback" role="status">{feedback}</span>
</div>

<style>
  .copy { display: flex; align-items: center; gap: 6px; position: relative; }
  .value { user-select: all; font-family: var(--mono); }
  .icon-button { min-height: 30px; width: 30px; }
  @media (pointer: coarse) {
    .icon-button { min-height: 36px; width: 36px; }
  }
  .feedback:not(:empty) {
    position: absolute; right: 0; bottom: 100%; z-index: 1; background: var(--ink); color: white;
    padding: 2px 7px; border-radius: 6px; white-space: nowrap; font: .82rem/1.55 system-ui;
    letter-spacing: normal;
  }
</style>
