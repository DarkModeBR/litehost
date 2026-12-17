<script>
  // "Atualizar (novo zip)": upload → preview (data files the zip would overwrite) → confirm.
  // Sends exactly what POST /api/bots/{id}/update reads: {uploadId, overwrite, replaceAll}.
  import { api } from '../lib/api.js'
  import { languageLabel } from '../lib/format.js'
  import Modal from './Modal.svelte'
  import ZipDrop from './ZipDrop.svelte'

  let { open = $bindable(false), bot, onupdated } = $props()

  let step = $state('upload') // upload | loading | preview | confirm | sending
  let upload = $state(null) // {uploadId, fileCount, fileName}
  let preview = $state(null) // {conflicts (capped list), conflictCount, dataFileCount, detection}
  let overwrite = $state({}) // path → true
  let replaceAll = $state(false)
  let wipeOk = $state(false)
  let error = $state('')

  const chosen = $derived(preview ? preview.conflicts.filter((p) => overwrite[p]) : [])
  const kept = $derived(preview ? (replaceAll ? 0 : Math.max(preview.dataFileCount - chosen.length, 0)) : 0)
  const allChecked = $derived(!!preview && preview.conflicts.length > 0 && chosen.length === preview.conflicts.length)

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
      const conflicts = p.conflicts ?? []
      preview = {
        conflicts,
        conflictCount: Math.max(p.conflictCount ?? 0, conflicts.length),
        dataFileCount: p.dataFileCount ?? 0,
        detection: p.detection,
      }
      overwrite = {}
      step = 'preview'
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'upload'
    }
  }

  function toggleAll() {
    const v = !allChecked
    overwrite = Object.fromEntries(preview.conflicts.map((p) => [p, v]))
  }

  async function send() {
    step = 'sending'
    error = ''
    try {
      const b = await api('POST', `/api/bots/${bot.id}/update`, {
        uploadId: upload.uploadId,
        overwrite: replaceAll ? [] : chosen,
        replaceAll,
      })
      open = false
      onupdated?.(b)
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'confirm'
    }
  }

  const n = (k, one, many) => (k === 1 ? `1 ${one}` : `${k} ${many}`)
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

    {#if !replaceAll}
      {#if preview.conflicts.length}
        <fieldset class="conflicts">
          <legend>
            O zip traz {n(preview.conflictCount, 'arquivo', 'arquivos')} com o mesmo nome de dados do bot.
            Por padrão os dados atuais ficam. Marque o que deve ser sobrescrito.
          </legend>
          <button class="btn btn-sm btn-ghost" type="button" onclick={toggleAll}>
            <i class="bi {allChecked ? 'bi-square' : 'bi-check2-square'}" aria-hidden="true"></i>{allChecked ? 'Desmarcar todos' : 'Marcar todos'}
          </button>
          <ul>
            {#each preview.conflicts as path (path)}
              <li>
                <label>
                  <input type="checkbox" bind:checked={overwrite[path]} />
                  <code>{path}</code>
                  <span class="muted">sobrescrever</span>
                </label>
              </li>
            {/each}
          </ul>
          {#if preview.conflictCount > preview.conflicts.length}
            <p class="muted more">
              e mais {preview.conflictCount - preview.conflicts.length} que não cabem na lista: esses mantêm os dados
              atuais. Para trocar todos, use "Substituir tudo".
            </p>
          {/if}
        </fieldset>
      {/if}
      <p class="kept num">
        {kept === 1 ? '1 arquivo de dados será mantido.' : `${kept} arquivos de dados serão mantidos.`}
      </p>
    {/if}

    <label class="wipe">
      <input type="checkbox" bind:checked={replaceAll} onchange={() => (wipeOk = false)} />
      <span>
        <strong>Substituir tudo (apaga os dados do bot)</strong>
        <span class="muted">Apaga a pasta do bot inteira e deixa só o conteúdo do novo zip.</span>
      </span>
    </label>

    <div class="actions">
      <button class="btn" type="button" onclick={reset}><i class="bi bi-arrow-repeat" aria-hidden="true"></i>Trocar zip</button>
      <button class="btn btn-primary" type="button" onclick={() => (step = 'confirm')}>Continuar</button>
    </div>
  {:else}
    {#if replaceAll}
      <div class="danger">
        <p><strong>Os dados do bot serão apagados.</strong></p>
        <p>
          {n(preview.dataFileCount, 'arquivo de dados', 'arquivos de dados')} (bancos .db, .json e outros que o bot
          gravou) {preview.dataFileCount === 1 ? 'será apagado' : 'serão apagados'}. "Restaurar versão anterior"
          volta só o código; não traz esses dados de volta.
        </p>
        <label class="wipe-ok">
          <input type="checkbox" bind:checked={wipeOk} disabled={step === 'sending'} />
          Sim, apagar os dados de {bot.name}
        </label>
      </div>
    {:else}
      <p>
        O bot será parado, o código trocado e as dependências reinstaladas. {kept === 1
          ? '1 arquivo de dados será mantido'
          : `${kept} arquivos de dados serão mantidos`}{chosen.length
          ? ` e ${n(chosen.length, 'será sobrescrito', 'serão sobrescritos')}`
          : ''}.
      </p>
      {#if chosen.length}
        <p class="warn">
          "Restaurar versão anterior" volta só o código: {chosen.length === 1
            ? 'o arquivo sobrescrito não volta ao que era e é apagado'
            : 'os arquivos sobrescritos não voltam ao que eram e são apagados'} se você restaurar depois.
        </p>
      {/if}
    {/if}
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
  .conflicts {
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 12px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
  }
  .conflicts legend {
    float: left;
    font-size: 0.875rem;
  }
  .conflicts .btn {
    justify-self: start;
  }
  .conflicts ul {
    max-height: 220px;
    overflow: auto;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .conflicts li label {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 4px 0;
    cursor: pointer;
  }
  .conflicts li .muted {
    margin-left: auto;
    font-size: 0.8rem;
  }
  .kept {
    font-weight: 550;
  }
  .wipe {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 12px;
    border: 1px solid rgb(239 68 68 / 0.35);
    border-radius: var(--r-sm);
    cursor: pointer;
    transition: background var(--t-fast);
  }
  .wipe:hover {
    background: rgb(239 68 68 / 0.05);
  }
  .wipe input {
    margin-top: 4px;
  }
  .wipe > span {
    display: grid;
    gap: 2px;
    font-size: 0.875rem;
  }
  .danger {
    display: grid;
    gap: 8px;
    padding: 14px;
    border: 1px solid rgb(239 68 68 / 0.35);
    border-radius: var(--r-sm);
    background: var(--bad-bg);
    color: var(--bad-text);
  }
  .wipe-ok {
    display: flex;
    align-items: center;
    gap: 8px;
    font-weight: 550;
    cursor: pointer;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }
</style>
