<script>
  // Versões tab: the last 3 uploaded zips. "Voltar para esta versão" shows the same data-file
  // review as the update dialog, then POST /versions/{vid}/apply (code only; the data stays).
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { formatBytes, formatDate, since } from '../lib/format.js'
  import { onBotJob } from '../lib/live.js'
  import { normalizePreview, applyBody, pluralize as n } from '../lib/conflicts.js'
  import { versionAvailable } from '../lib/versions.js'
  import Modal from './Modal.svelte'
  import ConflictReview from './ConflictReview.svelte'

  let { bot, disabled = false, onrolledback } = $props()

  let versions = $state(null) // [{id, createdAt (unix s), size, fileCount, current, available}]
  let loadError = $state('')

  let open = $state(false)
  let target = $state(null)
  let step = $state('loading') // loading | preview | confirm | sending
  let preview = $state(null)
  let overwrite = $state({})
  let replaceAll = $state(false)
  let wipeOk = $state(false)
  let error = $state('')

  async function load() {
    try {
      versions = await api('GET', `/api/bots/${bot.id}/versions`)
      loadError = ''
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(() => {
    load()
    // A new upload (update), a finished rollback or a restore from a backup changes which
    // version is current.
    return onBotJob(bot.id, (j) => {
      if ((j.job === 'rollback' || j.job === 'restore') && j.phase !== 'running') load()
    })
  })

  // Reload when the bot is updated from the dialog (its install starts: status → installing).
  let lastUpdated = bot.updatedAt
  $effect(() => {
    const u = bot.updatedAt
    if (u !== lastUpdated) {
      lastUpdated = u
      load()
    }
  })

  function reset() {
    target = null
    preview = null
    overwrite = {}
    replaceAll = false
    wipeOk = false
    error = ''
  }

  async function choose(v) {
    reset()
    target = v
    step = 'loading'
    open = true
    try {
      preview = normalizePreview(await api('POST', `/api/bots/${bot.id}/versions/${v.id}/preview`, {}))
      step = 'preview'
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'preview'
    }
  }

  async function send() {
    step = 'sending'
    error = ''
    try {
      const b = await api('POST', `/api/bots/${bot.id}/versions/${target.id}/apply`, applyBody(preview, overwrite, replaceAll))
      open = false
      onrolledback?.(b)
      load()
    } catch (e) {
      if (e.status === 401) return
      error = e.message
      step = 'confirm'
    }
  }
</script>

<div class="panel block">
  <div class="head">
    <h2><i class="bi bi-clock-history" aria-hidden="true"></i>Versões do código</h2>
    <p class="muted">
      O painel guarda os últimos 3 zips enviados. Voltar para uma versão troca só o código e reinstala as
      dependências; os dados do bot ficam como estão.
    </p>
  </div>

  {#if bot.codeRestoredAt}
    <p class="restored" role="note">
      <i class="bi bi-archive" aria-hidden="true"></i>
      <span>Código restaurado do backup de <strong>{formatDate(bot.codeRestoredAt * 1000)}</strong>. Ele não é nenhuma das versões abaixo, então nenhuma está marcada como atual.</span>
    </p>
  {/if}

  {#if loadError}
    <p class="form-error" role="alert">{loadError}</p>
    <div><button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
  {:else if versions === null}
    <div class="loading" role="status">
      <span class="sr-only">Carregando versões…</span>
      {#each { length: 2 } as _, i (i)}<span class="skeleton" style="height: 56px" aria-hidden="true"></span>{/each}
    </div>
  {:else if versions.length === 0}
    <div class="empty small">
      <span class="icon" aria-hidden="true"><i class="bi bi-clock-history"></i></span>
      <p>Nenhuma versão guardada ainda. Elas aparecem a cada zip enviado.</p>
    </div>
  {:else}
    <ul class="versions">
      {#each versions as v (v.id)}
        <li class:current={v.current}>
          <span class="ico" aria-hidden="true"><i class="bi {v.current ? 'bi-check-circle' : 'bi-file-earmark-zip'}"></i></span>
          <div class="info">
            <p class="when">
              <strong>{formatDate(v.createdAt * 1000)}</strong>
              {#if v.current}<span class="tag"><i class="bi bi-check2" aria-hidden="true"></i>atual</span>{/if}
              {#if !versionAvailable(v)}
                <span class="tag gone" title="O zip desta versão não está neste painel (ele foi recuperado de um backup do painel, que não guarda os zips). Envie o zip de novo por Atualizar.">
                  <i class="bi bi-file-earmark-x" aria-hidden="true"></i>arquivo indisponível
                </span>
              {/if}
            </p>
            <p class="muted meta num">
              {since(v.createdAt * 1000)} · {formatBytes(v.size)} · {n(v.fileCount, 'arquivo', 'arquivos')}
            </p>
          </div>
          {#if !v.current}
            <button
              class="btn btn-sm"
              type="button"
              disabled={disabled || !versionAvailable(v)}
              title={versionAvailable(v) ? undefined : 'O arquivo desta versão não está disponível neste painel.'}
              onclick={() => choose(v)}
            >
              <i class="bi bi-arrow-counterclockwise" aria-hidden="true"></i>Voltar para esta versão
            </button>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</div>

<Modal bind:open title="Voltar versão de {bot.name}" icon="bi-arrow-counterclockwise" locked={step === 'sending'} onclose={reset}>
  {#if step === 'loading'}
    <p class="muted dlg-loading" role="status"><span class="spinner" aria-hidden="true"></span>Comparando a versão com os arquivos do bot…</p>
  {:else if !preview}
    <p class="form-error" role="alert">{error}</p>
    <div class="actions"><button class="btn" type="button" onclick={() => (open = false)}>Fechar</button></div>
  {:else if step === 'preview'}
    <div class="summary">
      <p class="fname">
        <i class="bi bi-file-earmark-zip" aria-hidden="true"></i><strong>Versão de {formatDate(target.createdAt * 1000)}</strong>
      </p>
      <p class="muted num">{formatBytes(target.size)} · {n(target.fileCount, 'arquivo', 'arquivos')}</p>
    </div>
    <ConflictReview stage="preview" {preview} botName={bot.name} bind:overwrite bind:replaceAll bind:wipeOk />
    <div class="actions">
      <button class="btn" type="button" onclick={() => (open = false)}>Cancelar</button>
      <button class="btn btn-primary" type="button" onclick={() => (step = 'confirm')}>Continuar</button>
    </div>
  {:else}
    <ConflictReview stage="confirm" {preview} botName={bot.name} bind:overwrite bind:replaceAll bind:wipeOk busy={step === 'sending'} />
    {#if error}<p class="form-error" role="alert">{error}</p>{/if}
    <div class="actions">
      <button class="btn" type="button" disabled={step === 'sending'} onclick={() => (step = 'preview')}>Voltar</button>
      {#if replaceAll}
        <button class="btn btn-danger" type="button" disabled={!wipeOk || step === 'sending'} onclick={send}>
          <i class="bi bi-trash3" aria-hidden="true"></i>{step === 'sending' ? 'Voltando…' : 'Apagar dados e voltar'}
        </button>
      {:else}
        <button class="btn btn-primary" type="button" disabled={step === 'sending'} onclick={send}>
          <i class="bi bi-arrow-counterclockwise" aria-hidden="true"></i>{step === 'sending' ? 'Voltando…' : 'Voltar para esta versão'}
        </button>
      {/if}
    </div>
  {/if}
</Modal>

<style>
  .block {
    display: grid;
    gap: 16px;
    padding: 22px;
  }
  .head {
    display: grid;
    gap: 4px;
  }
  .head h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .head h2 .bi {
    color: var(--muted);
  }
  .head p {
    font-size: 0.875rem;
  }
  .restored {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    margin: 0;
    padding: 12px 14px;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--busy-bg);
    font-size: 0.875rem;
  }
  .restored .bi {
    color: var(--busy-ink);
    line-height: 1.4;
  }
  .loading {
    display: grid;
    gap: 8px;
  }
  .versions {
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .versions li {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 12px 14px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
  }
  .versions li.current {
    border-color: var(--border-strong);
    background: var(--raised);
  }
  .ico {
    display: grid;
    place-items: center;
    width: 34px;
    height: 34px;
    flex: none;
    border-radius: var(--r-sm);
    background: var(--raised);
    color: var(--muted);
    font-size: 1.05rem;
  }
  li.current .ico {
    color: var(--ok);
  }
  .info {
    display: grid;
    gap: 2px;
    min-width: 0;
    flex: 1;
  }
  .when {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
  }
  .meta {
    font-size: 0.8rem;
  }
  .versions .btn {
    flex: none;
  }
  .tag.gone {
    color: var(--warn-ink);
  }
  .empty.small {
    padding: 24px 16px;
  }
  .summary {
    display: grid;
    gap: 4px;
  }
  .fname {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .dlg-loading {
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
  .actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }
  @media (max-width: 560px) {
    .versions li {
      flex-wrap: wrap;
    }
  }
</style>
