<script>
  // Arquivos tab: browse the bot's app/ folder on its machine. Folders open in place, text
  // files open in FileEditor (CodeMirror, loaded on demand), anything can be downloaded, and
  // files can be uploaded (button or drag and drop, up to 100 MB each), renamed and deleted.
  // Every path is resolved by the agent inside app/; the panel only relays.
  import { untrack } from 'svelte'
  import { api, uploadForm } from '../lib/api.js'
  import { conflictingNames, crumbs, downloadFileUrl, downloadProbeUrl, fileIcon, filesUrl, isBinaryName, isDbName, joinPath, latest, nameError, parentPath } from '../lib/files.js'
  import { formatBytes, formatDate } from '../lib/format.js'
  import { toast } from '../lib/toast.js'
  import Modal from './Modal.svelte'
  import FileEditor from './FileEditor.svelte'

  // locked: a restore or move is running (the panel answers 409 meanwhile).
  // live: the bot is running, so a change asks to restart it.
  let { bot, offline = false, locked = false, live = false } = $props()

  let path = $state('')
  let entries = $state(null)
  let truncated = $state(false)
  let loading = $state(false)
  let loadError = $state('')
  let editing = $state(null) // path of the file open in the editor

  let uploads = $state([]) // [{id, name, progress, error}]
  const aborts = new Map() // upload id → abort() while it is in flight
  let dragging = $state(false)
  let fileInput = $state()
  let pendingFiles = $state([]) // waiting for the overwrite confirmation
  let overwriteOpen = $state(false)

  // New folder / new file / rename: one dialog.
  let nameOpen = $state(false)
  let nameMode = $state('mkdir') // mkdir | newfile | rename
  let nameTarget = $state(null)
  let nameValue = $state('')
  let nameBusy = $state(false)
  let nameServerError = $state('')
  let nameTouched = $state(false)

  let deleteOpen = $state(false)
  let deleteTarget = $state(null)
  let deleting = $state(false)
  let deleteError = $state('')

  let seq = 0
  const loads = latest() // fast clicks: only the newest listing is shown
  const busy = $derived(locked || offline)
  // Replacing a SQLite file under a running bot: it may write the old one back (or its -wal).
  const dbClash = $derived(live && conflictingNames(entries ?? [], pendingFiles).some(isDbName))
  const taken = $derived((entries ?? []).map((e) => e.name).filter((n) => n !== nameTarget?.name))
  const nameProblem = $derived(nameError(nameValue, taken))

  async function load(p = path) {
    if (busy) return
    const t = loads.next()
    loading = true
    try {
      const res = await api('GET', filesUrl(bot.id, p))
      if (!loads.current(t)) return
      path = p
      entries = res.entries ?? []
      truncated = !!res.truncated
      loadError = ''
    } catch (e) {
      if (!loads.current(t)) return
      if (e.status !== 401) {
        if (entries === null) loadError = e.message
        else toast.error(e.message)
      }
    } finally {
      if (loads.current(t)) loading = false
    }
  }

  // First load, and again when a relocation ends or the machine comes back.
  $effect(() => {
    if (!busy) untrack(() => load(path))
  })

  function openEntry(e) {
    const p = joinPath(path, e.name)
    if (e.other) {
      toast.error('Este item não é um arquivo comum (pipe, socket ou dispositivo) e não pode ser aberto.')
    } else if (e.dir) {
      load(p)
    } else if (isBinaryName(e.name)) {
      download(p)
    } else {
      editing = p
    }
  }

  // The panel is asked first (probe=1, no file sent) so a refusal shows its reason here; then
  // the browser gets a plain link and streams the file to disk itself.
  async function download(p) {
    try {
      await api('GET', downloadProbeUrl(bot.id, p))
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
      return
    }
    const a = document.createElement('a')
    a.href = downloadFileUrl(bot.id, p)
    a.download = ''
    document.body.appendChild(a)
    a.click()
    a.remove()
  }

  async function restart() {
    try {
      await api('POST', `/api/bots/${encodeURIComponent(bot.id)}/restart`)
      toast.info('Reiniciando o bot…')
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
    }
  }

  function changed(message) {
    if (live) toast.action(`${message} Reinicie o bot para aplicar.`, { label: 'Reiniciar bot', icon: 'bi-arrow-clockwise', run: restart })
    else toast.info(message)
  }

  // ---- uploads ----

  function pick(files) {
    const list = [...(files ?? [])]
    if (!list.length || busy) return
    const clash = conflictingNames(entries ?? [], list)
    const dirClash = clash.filter((n) => entries.find((e) => e.name === n)?.dir)
    if (dirClash.length) {
      toast.error(`Já existe uma pasta chamada "${dirClash[0]}" aqui.`)
      return
    }
    if (clash.length) {
      pendingFiles = list
      overwriteOpen = true
      return
    }
    send(list)
  }

  async function send(list) {
    const dir = path
    let ok = 0
    for (const file of list) {
      const id = ++seq
      uploads = [...uploads, { id, name: file.name, progress: 0, error: '' }]
      const set = (patch) => (uploads = uploads.map((u) => (u.id === id ? { ...u, ...patch } : u)))
      if (file.size > 100 * 1024 * 1024) {
        set({ error: 'O arquivo passa de 100 MB.' })
        continue
      }
      try {
        const url = `/api/bots/${encodeURIComponent(bot.id)}/files/upload?path=${encodeURIComponent(dir)}`
        const up = uploadForm(url, file, (f) => set({ progress: Math.min(f, 0.99) }))
        aborts.set(id, up.abort)
        await up.promise
        set({ progress: 1 })
        ok++
        setTimeout(() => (uploads = uploads.filter((u) => u.id !== id)), 1800)
      } catch (e) {
        set({ error: e.message }) // 'Envio cancelado.' after Cancelar
      } finally {
        aborts.delete(id)
      }
    }
    if (dir === path) load(dir)
    if (ok) changed(ok === 1 ? 'Arquivo enviado.' : `${ok} arquivos enviados.`)
  }

  function cancelUpload(id) {
    aborts.get(id)?.()
  }

  function onDrop(e) {
    e.preventDefault()
    dragging = false
    if (e.dataTransfer?.files?.length) pick(e.dataTransfer.files)
  }

  function onDragOver(e) {
    if (busy || ![...(e.dataTransfer?.types ?? [])].includes('Files')) return
    e.preventDefault()
    dragging = true
  }

  // ---- name dialog ----

  function askName(mode, target = null) {
    nameMode = mode
    nameTarget = target
    nameValue = target?.name ?? ''
    nameServerError = ''
    nameTouched = false
    nameOpen = true
  }

  async function submitName(e) {
    e.preventDefault()
    nameTouched = true
    if (nameProblem) return
    nameBusy = true
    nameServerError = ''
    const p = joinPath(path, nameValue)
    try {
      if (nameMode === 'mkdir') {
        await api('POST', `/api/bots/${encodeURIComponent(bot.id)}/files/mkdir`, { path: p })
      } else if (nameMode === 'newfile') {
        await api('PUT', `/api/bots/${encodeURIComponent(bot.id)}/files/content`, { path: p, content: '', expectMtime: 0 })
      } else {
        await api('POST', `/api/bots/${encodeURIComponent(bot.id)}/files/rename`, { path: joinPath(path, nameTarget.name), newPath: p })
      }
      nameOpen = false
      if (nameMode === 'newfile') editing = p
      else load(path)
    } catch (err) {
      if (err.status !== 401) nameServerError = err.message
    } finally {
      nameBusy = false
    }
  }

  const NAME_UI = {
    mkdir: { title: 'Nova pasta', icon: 'bi-folder-plus', label: 'Nome da pasta', action: 'Criar pasta', placeholder: 'dados' },
    newfile: { title: 'Novo arquivo', icon: 'bi-file-earmark-plus', label: 'Nome do arquivo', action: 'Criar e abrir', placeholder: 'config.json' },
    rename: { title: 'Renomear', icon: 'bi-pencil-square', label: 'Novo nome', action: 'Renomear', placeholder: '' },
  }
  const ui = $derived(NAME_UI[nameMode])

  // ---- delete ----

  function askDelete(e) {
    deleteTarget = e
    deleteError = ''
    deleteOpen = true
  }

  async function confirmDelete() {
    deleting = true
    deleteError = ''
    try {
      await api('DELETE', filesUrl(bot.id, joinPath(path, deleteTarget.name)))
      deleteOpen = false
      load(path)
    } catch (e) {
      if (e.status !== 401) deleteError = e.message
    } finally {
      deleting = false
    }
  }

  function closeEditor() {
    editing = null
    load(path)
  }
</script>

{#if editing}
  {#key editing}
    <FileEditor botId={bot.id} path={editing} {locked} onclose={closeEditor} onsaved={() => changed('Arquivo salvo.')} ondownload={download} />
  {/key}
{:else}
  <section class="files" aria-label="Arquivos do bot">
    <div class="panel intro">
      <div class="intro-text">
        <h2><i class="bi bi-folder2-open" aria-hidden="true"></i>Arquivos</h2>
        <p class="muted">A pasta do bot na máquina. Edite configs, baixe bancos e logs ou envie arquivos sem subir um zip novo.</p>
      </div>
      <div class="tools">
        <button class="btn btn-sm" type="button" disabled={busy || !entries} onclick={() => askName('newfile')}>
          <i class="bi bi-file-earmark-plus" aria-hidden="true"></i>Novo arquivo
        </button>
        <button class="btn btn-sm" type="button" disabled={busy || !entries} onclick={() => askName('mkdir')}>
          <i class="bi bi-folder-plus" aria-hidden="true"></i>Nova pasta
        </button>
        <button class="btn btn-primary btn-sm" type="button" disabled={busy || !entries} onclick={() => fileInput.click()}>
          <i class="bi bi-upload" aria-hidden="true"></i>Enviar
        </button>
        <input
          bind:this={fileInput}
          class="sr-only"
          type="file"
          multiple
          tabindex="-1"
          aria-hidden="true"
          onchange={(e) => {
            pick(e.currentTarget.files)
            e.currentTarget.value = ''
          }}
        />
      </div>
    </div>

    {#if locked}
      <div class="empty">
        <span class="icon" aria-hidden="true"><i class="bi bi-hourglass-split"></i></span>
        <h2>Arquivos indisponíveis agora</h2>
        <p>Disponível quando a restauração ou a mudança de máquina terminar.</p>
      </div>
    {:else if offline}
      <div class="empty">
        <span class="icon" aria-hidden="true"><i class="bi bi-wifi-off"></i></span>
        <h2>A máquina do bot está offline</h2>
        <p>Os arquivos ficam na máquina; eles aparecem aqui quando ela voltar.</p>
      </div>
    {:else if loadError && entries === null}
      <div class="empty failed">
        <span class="icon" aria-hidden="true"><i class="bi bi-exclamation-triangle"></i></span>
        <h2>Não foi possível listar os arquivos</h2>
        <p>{loadError}</p>
        <button class="btn" type="button" onclick={() => load(path)}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button>
      </div>
    {:else}
      <div
        class="panel browser"
        class:dragging
        role="region"
        aria-label="Lista de arquivos"
        ondragover={onDragOver}
        ondragleave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) dragging = false
        }}
        ondrop={onDrop}
      >
        <div class="toolbar">
          <nav class="crumbs" aria-label="Caminho">
            {#each crumbs(path) as c, i (c.path)}
              {#if i > 0}<i class="bi bi-chevron-right sep" aria-hidden="true"></i>{/if}
              {#if i === crumbs(path).length - 1}
                <span class="crumb-item current" aria-current="page">
                  {#if i === 0}<i class="bi bi-hdd-stack" aria-hidden="true"></i>{/if}{c.name}
                </span>
              {:else}
                <button class="crumb-item" type="button" onclick={() => load(c.path)}>
                  {#if i === 0}<i class="bi bi-hdd-stack" aria-hidden="true"></i>{/if}{c.name}
                </button>
              {/if}
            {/each}
          </nav>
          <button class="btn btn-ghost btn-icon btn-sm" type="button" title="Atualizar" aria-label="Atualizar a lista" disabled={loading} onclick={() => load(path)}>
            <i class="bi bi-arrow-clockwise" class:spin={loading} aria-hidden="true"></i>
          </button>
        </div>

        {#if uploads.length}
          <ul class="uploads" aria-label="Envios">
            {#each uploads as u (u.id)}
              <li class:bad={!!u.error} class:done={u.progress >= 1}>
                <i class="bi {u.error ? 'bi-x-circle' : u.progress >= 1 ? 'bi-check2-circle' : 'bi-cloud-arrow-up'}" aria-hidden="true"></i>
                <span class="u-name mono">{u.name}</span>
                <span class="u-state">{u.error || (u.progress >= 1 ? 'Enviado' : `${Math.round(u.progress * 100)}%`)}</span>
                {#if !u.error && u.progress < 1}
                  <button class="btn btn-ghost btn-sm" type="button" aria-label="Cancelar o envio de {u.name}" onclick={() => cancelUpload(u.id)}>Cancelar</button>
                {/if}
                {#if u.error}
                  <button class="btn btn-ghost btn-icon btn-sm" type="button" aria-label="Dispensar" onclick={() => (uploads = uploads.filter((x) => x.id !== u.id))}>
                    <i class="bi bi-x-lg" aria-hidden="true"></i>
                  </button>
                {/if}
                {#if !u.error && u.progress < 1}<span class="u-bar" style="--p: {u.progress}"></span>{/if}
              </li>
            {/each}
          </ul>
        {/if}

        {#if entries === null}
          <div class="loading" role="status">
            <span class="sr-only">Carregando arquivos…</span>
            {#each { length: 5 } as _, i (i)}<span class="skeleton" style="height: 38px" aria-hidden="true"></span>{/each}
          </div>
        {:else}
          <div class="list">
            <div class="row head" aria-hidden="true">
              <span>Nome</span>
              <span class="c-size">Tamanho</span>
              <span class="c-date">Modificado</span>
              <span class="c-act"></span>
            </div>
            <ul aria-label="Conteúdo de app/{path}">
              {#if path}
                <li class="row up">
                  <button class="name" type="button" onclick={() => load(parentPath(path))}>
                    <i class="bi bi-arrow-90deg-up ficon" aria-hidden="true"></i><span>..</span><span class="sr-only">Voltar para a pasta anterior</span>
                  </button>
                </li>
              {/if}
              {#each entries as e (e.name)}
                <li class="row" class:dir={e.dir}>
                  <button class="name" type="button" onclick={() => openEntry(e)} title={e.other ? 'Não pode ser aberto' : e.dir ? 'Abrir pasta' : isBinaryName(e.name) ? 'Baixar' : 'Abrir no editor'}>
                    <i class="bi {fileIcon(e)} ficon" aria-hidden="true"></i>
                    <span class="fname">{e.name}</span>
                    {#if e.link}<span class="tag link" title="Link simbólico">link</span>{/if}
                    {#if e.other}<span class="tag other" title="Pipe, socket ou dispositivo: não pode ser aberto">outro</span>{/if}
                  </button>
                  <span class="c-size num muted">{e.dir || e.other ? '—' : formatBytes(e.size)}</span>
                  <span class="c-date num muted">{formatDate(e.mtime)}</span>
                  <span class="c-act">
                    {#if !e.dir && !e.other}
                      <button class="btn btn-ghost btn-icon btn-sm" type="button" title="Baixar" aria-label="Baixar {e.name}" disabled={busy} onclick={() => download(joinPath(path, e.name))}>
                        <i class="bi bi-download" aria-hidden="true"></i>
                      </button>
                    {/if}
                    <button class="btn btn-ghost btn-icon btn-sm" type="button" title="Renomear" aria-label="Renomear {e.name}" disabled={busy} onclick={() => askName('rename', e)}>
                      <i class="bi bi-pencil" aria-hidden="true"></i>
                    </button>
                    <button class="btn btn-ghost btn-icon btn-sm danger" type="button" title="Apagar" aria-label="Apagar {e.name}" disabled={busy} onclick={() => askDelete(e)}>
                      <i class="bi bi-trash" aria-hidden="true"></i>
                    </button>
                  </span>
                </li>
              {:else}
                <li class="nothing">
                  <i class="bi bi-inbox" aria-hidden="true"></i>
                  <p>Pasta vazia. Arraste arquivos para cá ou use <strong>Enviar</strong>.</p>
                </li>
              {/each}
            </ul>
          </div>
          {#if truncated}
            <p class="foot muted"><i class="bi bi-info-circle" aria-hidden="true"></i>Mostrando os primeiros 5000 itens desta pasta.</p>
          {/if}
        {/if}

        {#if dragging}
          <div class="drop" aria-hidden="true">
            <i class="bi bi-cloud-arrow-up"></i>
            <strong>Solte para enviar para app/{path}</strong>
            <span>Até 100 MB por arquivo</span>
          </div>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<Modal bind:open={nameOpen} title={ui.title} icon={ui.icon} locked={nameBusy}>
  <form class="dialog" onsubmit={submitName} novalidate>
    <label class="field">
      <span class="label">{ui.label}</span>
      <input
        class="input mono"
        bind:value={nameValue}
        placeholder={ui.placeholder}
        maxlength="255"
        autocomplete="off"
        spellcheck="false"
        aria-invalid={nameTouched && !!nameProblem}
        oninput={() => (nameTouched = true)}
      />
      <span class="hint">Em app/{path ? `${path}/` : ''}</span>
    </label>
    {#if nameTouched && nameProblem}<p class="form-error" role="alert">{nameProblem}</p>{/if}
    {#if nameServerError}<p class="form-error" role="alert">{nameServerError}</p>{/if}
    <div class="dialog-actions">
      <button class="btn" type="button" disabled={nameBusy} onclick={() => (nameOpen = false)}>Cancelar</button>
      <button class="btn btn-primary" type="submit" disabled={nameBusy || (nameMode === 'rename' && nameValue === nameTarget?.name)}>
        <i class="bi {ui.icon}" aria-hidden="true"></i>{nameBusy ? 'Aguarde…' : ui.action}
      </button>
    </div>
  </form>
</Modal>

<Modal bind:open={deleteOpen} title={deleteTarget?.dir ? 'Apagar pasta?' : 'Apagar arquivo?'} icon="bi-trash" locked={deleting}>
  {#if deleteTarget}
    <p class="muted">
      <strong class="mono target">{deleteTarget.name}</strong>
      {#if deleteTarget.dir}
        e <strong>tudo o que está dentro dela</strong> serão apagados da máquina do bot.
      {:else}
        será apagado da máquina do bot.
      {/if}
      Não dá para desfazer (só restaurando um backup).
    </p>
  {/if}
  {#if deleteError}<p class="form-error" role="alert">{deleteError}</p>{/if}
  <div class="dialog-actions">
    <button class="btn" type="button" disabled={deleting} onclick={() => (deleteOpen = false)}>Cancelar</button>
    <button class="btn btn-danger" type="button" disabled={deleting} onclick={confirmDelete}>
      <i class="bi bi-trash" aria-hidden="true"></i>{deleting ? 'Apagando…' : 'Apagar'}
    </button>
  </div>
</Modal>

<Modal bind:open={overwriteOpen} title="Substituir arquivos?" icon="bi-files">
  <p class="muted">
    {#if conflictingNames(entries ?? [], pendingFiles).length === 1}
      Já existe <strong class="mono">{conflictingNames(entries ?? [], pendingFiles)[0]}</strong> nesta pasta. O arquivo enviado vai substituí-lo.
    {:else}
      Estes arquivos já existem nesta pasta e serão substituídos:
    {/if}
  </p>
  {#if conflictingNames(entries ?? [], pendingFiles).length > 1}
    <ul class="clash mono">
      {#each conflictingNames(entries ?? [], pendingFiles) as n (n)}<li>{n}</li>{/each}
    </ul>
  {/if}
  {#if dbClash}
    <p class="db-warn" role="note"><i class="bi bi-exclamation-triangle" aria-hidden="true"></i>Pare o bot antes de substituir um banco de dados em uso.</p>
  {/if}
  <div class="dialog-actions">
    <button class="btn" type="button" onclick={() => (overwriteOpen = false)}>Cancelar</button>
    <button
      class="btn btn-primary"
      type="button"
      onclick={() => {
        overwriteOpen = false
        send(pendingFiles)
      }}><i class="bi bi-upload" aria-hidden="true"></i>Substituir e enviar</button
    >
  </div>
</Modal>

<style>
  .files {
    display: grid;
    gap: 16px;
  }
  .intro {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 16px 24px;
    padding: 20px 22px;
    background:
      radial-gradient(120% 140% at 100% 0%, rgb(255 255 255 / 0.035), transparent 55%),
      var(--surface);
  }
  .intro-text {
    display: grid;
    gap: 4px;
    min-width: 0;
    flex: 1 1 320px;
  }
  .intro h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .intro h2 .bi {
    color: var(--muted);
  }
  .intro p {
    max-width: 64ch;
    font-size: 0.875rem;
  }
  .tools {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }
  .browser {
    position: relative;
    overflow: hidden;
    transition:
      border-color var(--t-fast),
      box-shadow var(--t-fast);
  }
  .browser.dragging {
    border-color: var(--muted);
    box-shadow: var(--ring);
  }
  .toolbar {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 10px 10px 14px;
    border-bottom: 1px solid var(--border);
  }
  .crumbs {
    display: flex;
    flex: 1;
    flex-wrap: wrap;
    align-items: center;
    gap: 2px;
    min-width: 0;
    font-size: 0.875rem;
  }
  .sep {
    color: var(--faint);
    font-size: 0.7rem;
  }
  .crumb-item {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    max-width: 22ch;
    padding: 4px 8px;
    overflow: hidden;
    border: 0;
    border-radius: 6px;
    background: none;
    color: var(--muted);
    font: inherit;
    font-family: var(--mono);
    font-size: 0.82rem;
    text-overflow: ellipsis;
    white-space: nowrap;
    cursor: pointer;
    transition:
      background var(--t-fast),
      color var(--t-fast);
  }
  button.crumb-item:hover {
    background: var(--raised);
    color: var(--text);
  }
  .crumb-item.current {
    color: var(--text);
    cursor: default;
  }
  .uploads {
    display: grid;
    gap: 6px;
    margin: 0;
    padding: 10px 12px;
    border-bottom: 1px solid var(--border);
    list-style: none;
  }
  .uploads li {
    position: relative;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 10px;
    overflow: hidden;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--raised);
    font-size: 0.84rem;
    animation: rise var(--t) var(--ease);
  }
  .uploads li.done .bi {
    color: var(--ok-ink);
  }
  .uploads li.bad {
    border-color: rgb(239 68 68 / 0.3);
    background: var(--bad-bg);
  }
  .uploads li.bad .bi-x-circle {
    color: var(--bad-ink);
  }
  .u-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .u-state {
    color: var(--muted);
    font-variant-numeric: tabular-nums;
  }
  .bad .u-state {
    color: var(--bad-text);
  }
  .u-bar {
    position: absolute;
    right: 0;
    bottom: 0;
    left: 0;
    height: 2px;
    background: linear-gradient(90deg, var(--text) calc(var(--p) * 100%), transparent 0);
    transition: background var(--t);
  }
  .loading {
    display: grid;
    gap: 6px;
    padding: 12px;
  }
  .list {
    padding: 6px;
  }
  .list ul {
    display: grid;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 96px 150px 112px;
    align-items: center;
    gap: 12px;
    min-height: 42px;
    padding: 0 6px 0 4px;
    border-radius: var(--r-sm);
    transition: background var(--t-fast);
  }
  .row:not(.head):hover,
  .row:focus-within {
    background: rgb(255 255 255 / 0.035);
  }
  .row.head {
    min-height: 32px;
    color: var(--faint);
    font-size: 0.72rem;
    font-weight: 600;
    letter-spacing: 0.06em;
    text-transform: uppercase;
  }
  .row.head > span:first-child {
    padding-left: 38px;
  }
  .name {
    display: flex;
    align-items: center;
    gap: 12px;
    min-width: 0;
    padding: 9px 8px;
    border: 0;
    border-radius: 6px;
    background: none;
    color: var(--text);
    font: inherit;
    font-size: 0.89rem;
    text-align: left;
    cursor: pointer;
  }
  .row.up .name {
    grid-column: 1 / -1;
    color: var(--muted);
  }
  .ficon {
    flex: none;
    width: 18px;
    color: var(--muted);
    font-size: 1.05rem;
    text-align: center;
    transition: transform var(--t-fast) var(--ease);
  }
  .row.dir .ficon {
    color: #d4d4d4;
  }
  .row:hover .ficon {
    transform: scale(1.08);
  }
  .fname {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .row.dir .fname {
    font-weight: 550;
  }
  .tag.link,
  .tag.other {
    flex: none;
    padding: 0 6px;
    font-size: 0.68rem;
  }
  .c-size {
    text-align: right;
    font-size: 0.82rem;
  }
  .c-date {
    font-size: 0.82rem;
  }
  .row.head .c-size {
    text-align: right;
  }
  .c-act {
    display: flex;
    justify-content: flex-end;
    gap: 2px;
    opacity: 0;
    transition: opacity var(--t-fast);
  }
  .row:hover .c-act,
  .row:focus-within .c-act,
  .row.head .c-act {
    opacity: 1;
  }
  @media (hover: none) {
    .c-act {
      opacity: 1;
    }
  }
  .danger:hover:not(:disabled) {
    color: var(--bad-ink);
  }
  .nothing {
    display: grid;
    justify-items: center;
    gap: 8px;
    padding: 40px 16px 44px;
    color: var(--muted);
    font-size: 0.875rem;
    text-align: center;
  }
  .nothing .bi {
    color: var(--faint);
    font-size: 1.6rem;
  }
  .foot {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 10px 16px 14px;
    border-top: 1px solid var(--border);
    font-size: 0.8rem;
  }
  .drop {
    position: absolute;
    inset: 0;
    display: grid;
    place-content: center;
    justify-items: center;
    gap: 6px;
    border: 2px dashed var(--border-strong);
    border-radius: var(--r-md);
    background: rgb(10 10 10 / 0.86);
    backdrop-filter: blur(3px);
    color: var(--muted);
    font-size: 0.85rem;
    pointer-events: none;
    animation: fade var(--t) ease-out;
  }
  .drop .bi {
    color: var(--text);
    font-size: 2rem;
    animation: bob 1.4s var(--ease) infinite;
  }
  .drop strong {
    color: var(--text);
    font-size: 0.95rem;
  }
  @keyframes fade {
    from {
      opacity: 0;
    }
  }
  @keyframes bob {
    50% {
      transform: translateY(-4px);
    }
  }
  .spin {
    display: inline-block;
    animation: spin 0.9s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  .dialog {
    display: grid;
    gap: 14px;
  }
  .dialog-actions {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 8px;
  }
  .target {
    color: var(--text);
    overflow-wrap: anywhere;
  }
  .db-warn {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    margin: 0;
    padding: 9px 12px;
    border-radius: var(--r-sm);
    background: var(--warn-bg);
    color: var(--warn-ink);
    font-size: 0.85rem;
  }
  .db-warn .bi {
    margin-top: 2px;
  }
  .clash {
    display: grid;
    gap: 4px;
    max-height: 180px;
    margin: 0;
    padding: 10px 12px 10px 28px;
    overflow: auto;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
    font-size: 0.82rem;
  }
  @media (max-width: 720px) {
    .row {
      grid-template-columns: minmax(0, 1fr) 80px 104px;
    }
    .c-date {
      display: none;
    }
  }
</style>
