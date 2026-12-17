<script>
  // Drop zone + file picker for a bot .zip. Checks the file locally (extension, 100 MB),
  // uploads it with progress and hands the server's {uploadId, detection, fileCount} to onuploaded.
  import { uploadZip } from '../lib/api.js'
  import { checkZipFile, MAX_UPLOAD_BYTES } from '../lib/checks.js'
  import { formatBytes } from '../lib/format.js'
  import UsageBar from './UsageBar.svelte'

  let { onuploaded, title = 'Solte o .zip do bot aqui', disabled = false } = $props()

  let input
  let dragging = $state(false)
  let busy = $state(false)
  let progress = $state(0)
  let fileName = $state('')
  let error = $state('')

  async function take(file) {
    if (busy || disabled) return
    error = checkZipFile(file)
    if (error) return
    busy = true
    progress = 0
    fileName = file.name
    try {
      const res = await uploadZip(file, (f) => (progress = f))
      onuploaded?.(res, file)
    } catch (e) {
      if (e.status !== 401) error = e.message
    } finally {
      busy = false
      if (input) input.value = ''
    }
  }

  function onDrop(e) {
    e.preventDefault()
    dragging = false
    const files = e.dataTransfer?.files
    if (!files?.length) return
    if (files.length > 1) {
      error = 'Solte apenas um arquivo .zip.'
      return
    }
    take(files[0])
  }

  function onDragOver(e) {
    e.preventDefault()
    if (!busy && !disabled) dragging = true
  }
</script>

<div
  class="drop"
  class:dragging
  class:busy
  role="group"
  aria-label="Envio do zip"
  ondragover={onDragOver}
  ondragleave={() => (dragging = false)}
  ondrop={onDrop}
>
  {#if busy}
    <div class="sending" role="status">
      <UsageBar
        label="Enviando {fileName}"
        value={Math.round(progress * 100)}
        max={100}
        detail="{Math.round(progress * 100)}%"
      />
      {#if progress >= 1}
        <p class="muted">Arquivo recebido. Lendo o conteúdo do zip…</p>
      {/if}
    </div>
  {:else}
    <div class="slot" aria-hidden="true">
      <span></span><span></span><span></span>
    </div>
    <p class="title">{title}</p>
    <p class="muted">ou</p>
    <button class="btn" type="button" {disabled} onclick={() => input.click()}>Escolher arquivo</button>
    <p class="hint">Somente .zip, até {formatBytes(MAX_UPLOAD_BYTES)}. Pastas como node_modules e .venv são ignoradas.</p>
  {/if}
  <input
    bind:this={input}
    class="sr-only"
    type="file"
    accept=".zip,application/zip"
    tabindex="-1"
    aria-hidden="true"
    onchange={(e) => take(e.currentTarget.files?.[0])}
  />
</div>
{#if error}
  <p class="form-error" role="alert">{error}</p>
{/if}

<style>
  .drop {
    display: grid;
    justify-items: center;
    gap: 8px;
    padding: 40px 24px;
    border: 1.5px dashed var(--line-strong);
    border-radius: var(--r-md);
    background: var(--surface);
    text-align: center;
    transition: border-color 0.12s, background 0.12s;
  }
  .drop.dragging {
    border-color: var(--accent);
    border-style: solid;
    background: var(--raised);
  }
  .drop.busy {
    justify-items: stretch;
    border-style: solid;
    text-align: left;
  }
  .sending {
    display: grid;
    gap: 10px;
    width: min(460px, 100%);
    justify-self: center;
  }
  /* A drive bay: three slots that light up while a file is dragged over. */
  .slot {
    display: grid;
    gap: 3px;
    width: 64px;
    margin-bottom: 8px;
  }
  .slot span {
    height: 5px;
    border-radius: 1px;
    background: var(--line-strong);
    transition: background 0.12s;
  }
  .dragging .slot span {
    background: var(--accent);
  }
  .title {
    font-size: 1.05rem;
    font-weight: 600;
  }
  .hint {
    max-width: 48ch;
    margin-top: 8px;
    font-size: 0.82rem;
    color: var(--muted);
  }
  .form-error {
    margin-top: 12px;
  }
  @media (prefers-reduced-motion: reduce) {
    .drop,
    .slot span {
      transition: none;
    }
  }
</style>
