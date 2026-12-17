<script>
  // Shows text exactly as given, with a copy button. Without clipboard access the text is
  // selected so the user can press Ctrl+C.
  import { copyText } from '../lib/clipboard.js'

  let { text, label = 'Copiar' } = $props()
  let codeEl
  let copyState = $state('idle') // idle | copied | selected

  async function copy() {
    copyState = await copyText(text, codeEl)
  }
</script>

<div class="copy">
  <pre><code bind:this={codeEl}>{text}</code></pre>
  <div class="row">
    <button class="btn btn-sm" class:done={copyState === 'copied'} type="button" onclick={copy}>
      <i class="bi {copyState === 'copied' ? 'bi-check2' : 'bi-clipboard'}" aria-hidden="true"></i>
      {copyState === 'copied' ? 'Copiado' : label}
    </button>
    <span class="feedback" role="status">
      {#if copyState === 'copied'}Comando copiado para a área de transferência.{/if}
      {#if copyState === 'selected'}Texto selecionado. Pressione Ctrl+C para copiar.{/if}
    </span>
  </div>
</div>

<style>
  .copy {
    display: grid;
    gap: 10px;
  }
  pre {
    margin: 0;
    padding: 14px 16px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--console);
    overflow-x: auto;
    font-size: 0.8rem;
    line-height: 1.65;
    white-space: pre-wrap;
    word-break: break-all;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
  }
  .done {
    border-color: rgb(34 197 94 / 0.4);
    color: var(--ok-ink);
  }
  .feedback {
    font-size: 0.8125rem;
    color: var(--muted);
  }
</style>
