<script>
  // Shows text exactly as given, with a copy button. Without clipboard access the text is
  // selected so the user can press Ctrl+C.
  let { text, label = 'Copiar' } = $props()
  let codeEl
  let copyState = $state('idle') // idle | copied | selected

  function selectText() {
    const range = document.createRange()
    range.selectNodeContents(codeEl)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
  }

  async function copy() {
    try {
      if (!navigator.clipboard) throw new Error('sem clipboard')
      await navigator.clipboard.writeText(text)
      copyState = 'copied'
    } catch {
      selectText()
      copyState = 'selected'
    }
  }
</script>

<div class="copy">
  <pre><code bind:this={codeEl}>{text}</code></pre>
  <div class="row">
    <button class="btn btn-sm" type="button" onclick={copy}>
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
    border: 1px solid var(--line-strong);
    border-radius: var(--r-sm);
    background: #0e141c;
    overflow-x: auto;
    font-family: var(--mono);
    font-size: 0.84rem;
    line-height: 1.6;
    white-space: pre-wrap;
    word-break: break-all;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
  }
  .feedback {
    font-size: 0.84rem;
    color: var(--muted);
  }
</style>
