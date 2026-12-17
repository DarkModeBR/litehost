<script>
  // Inline value (an IP, an id) in mono with an icon-only copy button.
  import { copyText } from '../lib/clipboard.js'

  let { text, label = 'Copiar', empty = '—' } = $props()
  let valueEl = $state(null)
  let copyState = $state('idle') // idle | copied | selected
  let timer

  const copied = $derived(copyState === 'copied')

  async function copy() {
    copyState = await copyText(text, valueEl)
    clearTimeout(timer)
    timer = setTimeout(() => (copyState = 'idle'), 1800)
  }

  $effect(() => () => clearTimeout(timer))
</script>

<span class="copytext">
  {#if text}
    <span class="value mono" bind:this={valueEl}>{text}</span>
    <button
      class="btn btn-ghost btn-icon btn-sm"
      class:done={copied}
      type="button"
      aria-label={copied ? 'Copiado' : label}
      title={copied ? 'Copiado' : label}
      onclick={copy}
    >
      <i class="bi {copied ? 'bi-check2' : 'bi-clipboard'}" aria-hidden="true"></i>
    </button>
    <span class="sr-only" role="status">
      {copied ? 'Copiado.' : copyState === 'selected' ? 'Texto selecionado. Pressione Ctrl+C para copiar.' : ''}
    </span>
  {:else}
    <span class="value muted">{empty}</span>
  {/if}
</span>

<style>
  .copytext {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
  }
  .value {
    overflow: hidden;
    font-size: 0.85rem;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .done {
    color: var(--ok-ink);
  }
</style>
