<script>
  // Editor for one text file of the bot (up to 1 MB). CodeMirror is loaded with import() only
  // here, so the rest of the panel never downloads it. Saving sends the mtime the file had
  // when it was opened: if the bot (or another tab) changed it meanwhile, the panel answers
  // 409 and the user chooses between reloading and saving over it.
  import { onMount, tick } from 'svelte'
  import { api } from '../lib/api.js'
  import { baseName, downloadFileUrl, filesUrl, languageFor, languageLabel, parentPath } from '../lib/files.js'
  import { formatBytes } from '../lib/format.js'
  import Modal from './Modal.svelte'

  let { botId, path, locked = false, onclose, onsaved } = $props()

  let host = $state() // the editor's parent element
  let ed = null // the CodeMirror handle
  let phase = $state('loading') // loading | ready | error
  let loadError = $state('')
  let mtime = 0
  let size = $state(0)
  let dirty = $state(false)
  let saving = $state(false)
  let saveError = $state('')
  let conflict = $state(false)
  let wrap = $state(false)
  let cursor = $state({ line: 1, col: 1 })
  let lines = $state(0)
  let discardOpen = $state(false)

  const name = $derived(baseName(path))
  const dir = $derived(parentPath(path))
  const lang = $derived(languageFor(name))
  // The agent's answer for files the editor can't open: offer the download instead.
  const downloadable = $derived(/Baixar/.test(loadError))

  onMount(() => {
    let gone = false
    ;(async () => {
      try {
        const [file, mod] = await Promise.all([api('GET', filesUrl(botId, path, '/content')), import('../lib/editor.js')])
        if (gone) return
        mtime = file.mtime
        size = file.size
        phase = 'ready'
        await tick() // let the editor's host render
        ed = await mod.createEditor(host, {
          doc: file.content,
          lang,
          wrap,
          onChange: (d) => {
            dirty = d
            lines = ed?.lines() ?? lines
          },
          onCursor: (c) => (cursor = c),
        })
        if (gone) {
          ed.destroy()
          return
        }
        lines = ed.lines()
        ed.focus()
      } catch (e) {
        if (gone || e.status === 401) return
        loadError = e.message || 'Não foi possível abrir o editor.'
        phase = 'error'
      }
    })()
    return () => {
      gone = true
      ed?.destroy()
      ed = null
    }
  })

  async function save(force = false) {
    if (!ed || saving || locked || (!dirty && !force)) return
    saving = true
    saveError = ''
    try {
      let expect = mtime
      if (force) expect = (await api('GET', filesUrl(botId, path, '/content'))).mtime
      const text = ed.text()
      const res = await api('PUT', `/api/bots/${encodeURIComponent(botId)}/files/content`, { path, content: text, expectMtime: expect })
      mtime = res.mtime
      size = new TextEncoder().encode(text).length
      conflict = false
      ed.markClean()
      onsaved?.(path)
    } catch (e) {
      if (e.status === 409 && !force && /mudou/.test(e.message)) conflict = true
      else if (e.status !== 401) saveError = e.message
    } finally {
      saving = false
    }
  }

  async function reload() {
    saveError = ''
    try {
      const file = await api('GET', filesUrl(botId, path, '/content'))
      mtime = file.mtime
      size = file.size
      ed?.reset(file.content)
      lines = ed?.lines() ?? 0
      conflict = false
    } catch (e) {
      if (e.status !== 401) saveError = e.message
    }
  }

  function close() {
    if (dirty) discardOpen = true
    else onclose?.()
  }

  function onKey(e) {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
      e.preventDefault()
      save()
    }
  }

  function toggleWrap() {
    wrap = !wrap
    ed?.setWrap(wrap)
  }

  function beforeUnload(e) {
    if (dirty) e.preventDefault()
  }
</script>

<svelte:window onkeydown={onKey} onbeforeunload={beforeUnload} />

<div class="editor panel">
  <header class="bar">
    <button class="btn btn-ghost btn-sm back" type="button" onclick={close} title="Voltar para a lista de arquivos">
      <i class="bi bi-arrow-left" aria-hidden="true"></i><span>Arquivos</span>
    </button>
    <div class="file">
      <span class="fname">
        <strong class="mono">{name}</strong>
        {#if dirty}<span class="dirty" title="Alterações não salvas" aria-label="Alterações não salvas"></span>{/if}
      </span>
      <span class="where muted mono">app/{dir ? `${dir}/` : ''}</span>
    </div>
    <div class="actions">
      <button class="btn btn-ghost btn-icon btn-sm" class:on={wrap} type="button" aria-pressed={wrap} title="Quebrar linhas longas" aria-label="Quebrar linhas longas" onclick={toggleWrap} disabled={phase !== 'ready'}>
        <i class="bi bi-text-wrap" aria-hidden="true"></i>
      </button>
      <a class="btn btn-ghost btn-icon btn-sm" href={downloadFileUrl(botId, path)} download title="Baixar" aria-label="Baixar {name}">
        <i class="bi bi-download" aria-hidden="true"></i>
      </a>
      <button class="btn btn-primary btn-sm" type="button" disabled={phase !== 'ready' || !dirty || saving || locked} onclick={() => save()}>
        <i class="bi bi-floppy" aria-hidden="true"></i>{saving ? 'Salvando…' : 'Salvar'}
        <kbd>Ctrl S</kbd>
      </button>
    </div>
  </header>

  {#if conflict || saveError || locked}
    <div class="notes">
  {#if conflict}
    <div class="note-warn conflict" role="alert">
      <div>
        <strong>O arquivo mudou desde que você abriu.</strong>
        <span>O bot (ou outra aba) salvou uma versão nova. Recarregue para ver a versão atual ou salve por cima dela.</span>
        <div class="row">
          <button class="btn btn-sm" type="button" onclick={reload}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Recarregar (descarta suas alterações)</button>
          <button class="btn btn-sm" type="button" disabled={saving || locked} onclick={() => save(true)}><i class="bi bi-floppy" aria-hidden="true"></i>Salvar por cima</button>
        </div>
      </div>
    </div>
  {/if}
  {#if saveError}<p class="form-error" role="alert">{saveError}</p>{/if}
  {#if locked}<p class="note-warn">Salvar fica disponível quando a restauração ou a mudança de máquina terminar.</p>{/if}
    </div>
  {/if}

  <div class="body">
    {#if phase === 'loading'}
      <div class="loading" role="status">
        <span class="sr-only">Abrindo o arquivo…</span>
        {#each [62, 40, 78, 55, 30, 70, 46] as w, i (i)}
          <span class="skeleton" style="width: {w}%" aria-hidden="true"></span>
        {/each}
      </div>
    {:else if phase === 'error'}
      <div class="empty failed">
        <span class="icon" aria-hidden="true"><i class="bi {downloadable ? 'bi-file-earmark-binary' : 'bi-exclamation-triangle'}"></i></span>
        <h2>{downloadable ? 'Este arquivo não abre no editor' : 'Não foi possível abrir o arquivo'}</h2>
        <p>{loadError}</p>
        <div class="row center">
          {#if downloadable}
            <a class="btn btn-primary" href={downloadFileUrl(botId, path)} download><i class="bi bi-download" aria-hidden="true"></i>Baixar {name}</a>
          {/if}
          <button class="btn" type="button" onclick={() => onclose?.()}><i class="bi bi-arrow-left" aria-hidden="true"></i>Voltar</button>
        </div>
      </div>
    {:else}
      <div class="cm-host" bind:this={host}></div>
    {/if}
  </div>

  <footer class="status muted">
    <span><i class="bi bi-code-slash" aria-hidden="true"></i>{languageLabel(lang)}</span>
    {#if phase === 'ready'}
      <span class="num">Ln {cursor.line}, Col {cursor.col}</span>
      <span class="num">{lines} {lines === 1 ? 'linha' : 'linhas'}</span>
      <span class="num">{formatBytes(size)}</span>
      <span class="state" class:changed={dirty}>
        <i class="bi {dirty ? 'bi-circle-fill' : 'bi-check2'}" aria-hidden="true"></i>{dirty ? 'Não salvo' : 'Salvo'}
      </span>
    {/if}
  </footer>
</div>

<Modal bind:open={discardOpen} title="Descartar alterações?" icon="bi-exclamation-triangle">
  <p class="muted">As alterações em <strong class="mono">{name}</strong> ainda não foram salvas e serão perdidas.</p>
  <div class="row end">
    <button class="btn" type="button" onclick={() => (discardOpen = false)}>Continuar editando</button>
    <button
      class="btn btn-danger"
      type="button"
      onclick={() => {
        discardOpen = false
        onclose?.()
      }}><i class="bi bi-trash" aria-hidden="true"></i>Descartar</button
    >
  </div>
</Modal>

<style>
  .editor {
    display: flex;
    flex-direction: column;
    overflow: hidden;
    animation: rise var(--t) var(--ease);
  }
  .bar {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 10px 12px;
    border-bottom: 1px solid var(--border);
    background:
      radial-gradient(120% 160% at 0% 0%, rgb(255 255 255 / 0.03), transparent 60%),
      var(--surface);
  }
  .back span {
    margin-left: 2px;
  }
  .file {
    display: grid;
    flex: 1;
    min-width: 0;
    padding-left: 14px;
    border-left: 1px solid var(--border);
  }
  .fname {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }
  .fname strong {
    overflow: hidden;
    font-size: 0.92rem;
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dirty {
    flex: none;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--warn);
    box-shadow: 0 0 0 3px rgb(245 158 11 / 0.18);
    animation: pulse 1.8s ease-in-out infinite;
  }
  @keyframes pulse {
    50% {
      box-shadow: 0 0 0 5px rgb(245 158 11 / 0.06);
    }
  }
  .where {
    overflow: hidden;
    font-size: 0.75rem;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .actions {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .on {
    background: var(--raised);
    color: var(--text);
  }
  kbd {
    margin-left: 4px;
    padding: 1px 5px;
    border: 1px solid rgb(10 10 10 / 0.25);
    border-radius: 4px;
    font-family: var(--mono);
    font-size: 0.66rem;
    opacity: 0.7;
  }
  .notes {
    display: grid;
    gap: 8px;
    padding: 12px;
    border-bottom: 1px solid var(--border);
  }
  .conflict > div {
    display: grid;
    gap: 6px;
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-top: 4px;
  }
  .row.center {
    justify-content: center;
  }
  .row.end {
    justify-content: flex-end;
  }
  .body {
    height: clamp(360px, 68vh, 760px);
    background: var(--bg);
  }
  .cm-host {
    height: 100%;
  }
  .loading {
    display: grid;
    gap: 12px;
    padding: 18px 20px;
  }
  .loading .skeleton {
    height: 12px;
  }
  .body .empty {
    height: 100%;
    align-content: center;
    border: 0;
  }
  .status {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px 18px;
    padding: 7px 14px;
    border-top: 1px solid var(--border);
    background: var(--surface);
    font-size: 0.75rem;
  }
  .status span {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .state {
    margin-left: auto;
    color: var(--ok-ink);
  }
  .state.changed {
    color: var(--warn);
  }
  .state.changed .bi {
    font-size: 0.5rem;
  }
  @media (max-width: 640px) {
    .back span,
    kbd,
    .where {
      display: none;
    }
    .file {
      padding-left: 10px;
    }
  }
</style>
