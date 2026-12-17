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
      <div class="file">
        <i class="bi bi-file-earmark-zip" aria-hidden="true"></i>
        <span>{fileName}</span>
      </div>
      <UsageBar
        label="Enviando"
        value={Math.round(progress * 100)}
        max={100}
        detail="{Math.round(progress * 100)}%"
      />
      {#if progress >= 1}
        <p class="muted">Arquivo recebido. Lendo o conteúdo do zip…</p>
      {/if}
    </div>
  {:else}
    <span class="badge-icon" aria-hidden="true">
      <i class="bi {dragging ? 'bi-box-arrow-in-down' : 'bi-cloud-arrow-up'}"></i>
    </span>
    <p class="title">{dragging ? 'Pode soltar' : title}</p>
    <p class="muted or">ou</p>
    <button class="btn" type="button" {disabled} onclick={() => input.click()}>
      <i class="bi bi-folder2-open" aria-hidden="true"></i>Escolher arquivo
    </button>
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
    gap: 6px;
    padding: 44px 24px;
    border: 1.5px dashed var(--border-strong);
    border-radius: var(--r-lg);
    background:
      radial-gradient(70% 90% at 50% 0%, rgb(255 255 255 / 0.035), transparent 70%),
      var(--surface);
    text-align: center;
    transition:
      border-color var(--t),
      background var(--t),
      transform var(--t) var(--ease);
  }
  .drop.dragging {
    border-color: var(--text);
    border-style: solid;
    background:
      radial-gradient(70% 90% at 50% 0%, rgb(255 255 255 / 0.07), transparent 70%),
      var(--raised);
    transform: scale(1.01);
  }
  .drop.busy {
    justify-items: stretch;
    border-style: solid;
    text-align: left;
  }
  .sending {
    display: grid;
    gap: 12px;
    width: min(460px, 100%);
    justify-self: center;
  }
  .file {
    display: flex;
    align-items: center;
    gap: 10px;
    font-weight: 600;
    overflow-wrap: anywhere;
  }
  .badge-icon {
    display: grid;
    place-items: center;
    width: 56px;
    height: 56px;
    margin-bottom: 10px;
    border: 1px solid var(--border-strong);
    border-radius: 16px;
    background: var(--raised);
    font-size: 1.5rem;
    transition: transform var(--t) var(--ease);
  }
  .dragging .badge-icon {
    transform: translateY(-3px);
  }
  .title {
    font-size: 1.05rem;
    font-weight: 600;
  }
  .or {
    font-size: 0.85rem;
  }
  .btn {
    margin-top: 4px;
  }
  .hint {
    max-width: 48ch;
    margin-top: 10px;
  }
  .form-error {
    margin-top: 12px;
  }
</style>
