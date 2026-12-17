<script>
  // "Atualizar (novo zip)": upload → preview (data files the zip would overwrite) → confirm.
  // Sends exactly what POST /api/bots/{id}/update reads: {uploadId, overwrite, replaceAll}.
  import { api } from '../lib/api.js'
  import { languageLabel } from '../lib/format.js'
  import Modal from './Modal.svelte'
  import ZipDrop from './ZipDrop.svelte'
  import ConflictReview from './ConflictReview.svelte'
  import { normalizePreview, applyBody, pluralize as n } from '../lib/conflicts.js'

  let { open = $bindable(false), bot, onupdated } = $props()

  let step = $state('upload') // upload | loading | preview | confirm | sending
  let upload = $state(null) // {uploadId, fileCount, fileName}
  let preview = $state(null) // {conflicts (capped list), conflictCount, dataFileCount, detection}
  let overwrite = $state({}) // path → true
  let replaceAll = $state(false)
  let wipeOk = $state(false)
  let error = $state('')

  function reset() {
    step = 'upload'
    upload = null
    preview = null
    overwrite = {}
    replaceAll = false
    wipeOk = false
    error = ''
  }

  async function onUploaded(res, file) {
    upload = { uploadId: res.uploadId, fileCount: res.fileCount, fileName: file.name }
    step = 'loading'
    error = ''
    try {
      const p = await api('POST', `/api/bots/${bot.id}/update/preview`, { uploadId: res.uploadId })
      preview = normalizePreview(p)
      overwrite = {}
      step = 'preview'
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'upload'
    }
  }

  async function send() {
    step = 'sending'
    error = ''
    try {
      const b = await api('POST', `/api/bots/${bot.id}/update`, {
        uploadId: upload.uploadId,
        ...applyBody(preview, overwrite, replaceAll),
      })
      open = false
      onupdated?.(b)
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'confirm'
    }
  }
</script>

<Modal bind:open title="Atualizar {bot.name}" icon="bi-cloud-arrow-up" locked={step === 'sending'} onclose={reset}>
  <ol class="steps" aria-label="Etapas">
    <li class:on={step === 'upload' || step === 'loading'}>Enviar zip</li>
    <li class:on={step === 'preview'}>Revisar</li>
    <li class:on={step === 'confirm' || step === 'sending'}>Confirmar</li>
  </ol>

  {#if step === 'upload'}
    <p class="muted">
      O código é trocado pelo do novo zip e as dependências são reinstaladas. Variáveis de ambiente e
      limite de RAM continuam iguais. Arquivos que o bot criou ou alterou (dados) são mantidos.
    </p>
    <ZipDrop title="Solte o novo .zip aqui" onuploaded={onUploaded} />
    {#if error}<p class="form-error" role="alert">{error}</p>{/if}
    <div class="actions">
      <button class="btn" type="button" onclick={() => (open = false)}>Cancelar</button>
    </div>
  {:else if step === 'loading'}
    <p class="muted loading" role="status"><span class="spinner" aria-hidden="true"></span>Comparando o zip com os arquivos do bot…</p>
  {:else if step === 'preview'}
    <div class="summary">
      <p class="fname"><i class="bi bi-file-earmark-zip" aria-hidden="true"></i><strong>{upload.fileName}</strong></p>
      <p class="muted">
        {n(upload.fileCount, 'arquivo', 'arquivos')}. {languageLabel(preview.detection?.language)}, entrada
        <code>{preview.detection?.entry || bot.entry}</code>.
      </p>
      {#if preview.detection?.language && preview.detection.language !== bot.language}
        <p class="warn">
          O zip parece ser {languageLabel(preview.detection.language)}, mas o bot é {languageLabel(bot.language)}.
          A atualização mantém a linguagem e a entrada atuais.
        </p>
      {/if}
    </div>

    <ConflictReview stage="preview" {preview} botName={bot.name} bind:overwrite bind:replaceAll bind:wipeOk />

    <div class="actions">
      <button class="btn" type="button" onclick={reset}><i class="bi bi-arrow-repeat" aria-hidden="true"></i>Trocar zip</button>
      <button class="btn btn-primary" type="button" onclick={() => (step = 'confirm')}>Continuar</button>
    </div>
  {:else}
    <ConflictReview stage="confirm" {preview} botName={bot.name} bind:overwrite bind:replaceAll bind:wipeOk busy={step === 'sending'} />
    {#if error}<p class="form-error" role="alert">{error}</p>{/if}
    <div class="actions">
      <button class="btn" type="button" disabled={step === 'sending'} onclick={() => (step = 'preview')}>Voltar</button>
      {#if replaceAll}
        <button class="btn btn-danger" type="button" disabled={!wipeOk || step === 'sending'} onclick={send}>
          <i class="bi bi-trash3" aria-hidden="true"></i>{step === 'sending' ? 'Atualizando…' : 'Apagar dados e atualizar'}
        </button>
      {:else}
        <button class="btn btn-primary" type="button" disabled={step === 'sending'} onclick={send}>
          <i class="bi bi-cloud-arrow-up" aria-hidden="true"></i>{step === 'sending' ? 'Atualizando…' : 'Atualizar bot'}
        </button>
      {/if}
    </div>
  {/if}
</Modal>

<style>
  .steps {
    display: flex;
    gap: 6px;
    margin: -4px 0 0;
    padding: 0;
    list-style: none;
    counter-reset: step;
    font-size: 0.8rem;
    color: var(--muted);
  }
  .steps li {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    counter-increment: step;
    padding: 3px 10px 3px 4px;
    border-radius: var(--r-pill);
  }
  .steps li::before {
    content: counter(step);
    display: grid;
    place-items: center;
    width: 18px;
    height: 18px;
    border: 1px solid var(--border-strong);
    border-radius: 50%;
    font-size: 0.7rem;
    font-weight: 600;
  }
  .steps li.on {
    background: var(--raised);
    color: var(--text);
    font-weight: 600;
  }
  .steps li.on::before {
    border-color: var(--text);
    background: var(--text);
    color: var(--primary-ink);
  }
  .summary {
    display: grid;
    gap: 4px;
  }
  .fname {
    display: flex;
    align-items: center;
    gap: 8px;
    overflow-wrap: anywhere;
  }
  .loading {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .spinner {
    width: 16px;
    height: 16px;
    border: 2px solid var(--border-strong);
    border-top-color: var(--text);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  code {
    font-size: 0.85em;
    overflow-wrap: anywhere;
  }
  .warn {
    margin-top: 6px;
    font-size: 0.875rem;
    color: var(--warn-ink);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }
</style>
