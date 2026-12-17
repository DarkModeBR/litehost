<script>
  // Novo bot: drop the zip → form pre-filled from the server's detection → POST /api/bots.
  import { onMount, tick } from 'svelte'
  import { api } from '../lib/api.js'
  import { onNodeUpdated } from '../lib/live.js'
  import { navigate } from '../lib/router.js'
  import { rowsToEnv } from '../lib/checks.js'
  import { languageLabel, languageIcon, formatMB } from '../lib/format.js'
  import { toast } from '../lib/toast.js'
  import ZipDrop from '../components/ZipDrop.svelte'
  import EnvEditor from '../components/EnvEditor.svelte'
  import NodeMark from '../components/NodeMark.svelte'

  let upload = $state(null) // {uploadId, fileCount, fileName, detection}
  let nodes = $state([])
  let nodesError = $state('')

  let name = $state('')
  let language = $state('')
  let entry = $state('')
  let memoryMb = $state(128)
  let nodeId = $state('auto')
  let envRows = $state([])

  let sending = $state(false)
  let error = $state('')
  let nodeError = $state('')
  let machinePicker = $state(null)

  const det = $derived(upload?.detection)
  const heavy = $derived((det?.heavyDeps?.length ?? 0) > 0)

  async function loadNodes() {
    try {
      nodes = await api('GET', '/api/nodes')
      nodesError = ''
    } catch (e) {
      if (e.status !== 401) nodesError = e.message
    }
  }

  // Machines renamed or restyled meanwhile show up with their new look.
  onMount(() => {
    loadNodes()
    return onNodeUpdated(loadNodes)
  })

  function nameFrom(fileName) {
    const base = fileName.replace(/\.zip$/i, '').replace(/[\s_]+/g, ' ').trim()
    return [...base].slice(0, 40).join('') || 'meu-bot'
  }

  function onUploaded(res, file) {
    const d = res.detection ?? {}
    upload = { uploadId: res.uploadId, fileCount: res.fileCount, fileName: file.name, detection: d }
    name = nameFrom(file.name)
    language = d.ambiguous ? '' : d.language
    entry = d.entry ?? ''
    memoryMb = d.suggestedMemoryMb || 128
    error = ''
    nodeError = ''
    loadNodes()
  }

  function restart() {
    upload = null
    error = ''
    nodeError = ''
  }

  async function submit(e) {
    e.preventDefault()
    error = ''
    nodeError = ''
    const env = rowsToEnv(envRows)
    if (det?.ambiguous && !language) {
      error = 'Escolha a linguagem do bot.'
      return
    }
    if (env.errors.length) {
      error = 'Corrija as variáveis de ambiente marcadas.'
      return
    }
    sending = true
    try {
      const b = await api('POST', '/api/bots', {
        uploadId: upload.uploadId,
        name: name.trim(),
        language,
        entry: entry.trim(),
        memoryMb: Number(memoryMb),
        nodeId,
        env: env.env,
      })
      toast.info(`Bot ${b.name} criado. Instalando dependências…`)
      navigate(`#/bots/${b.id}`)
    } catch (err) {
      sending = false
      if (err.status === 401) return
      if (err.status === 409 && err.data?.needsChoice) {
        nodeError = err.message
        await tick() // the fieldset must be enabled again before a radio can take focus
        const radios = machinePicker?.querySelectorAll('input:not(:disabled)') ?? []
        ;([...radios].find((r) => r.checked) ?? radios[0])?.focus()
      } else {
        error = err.message
      }
    }
  }
</script>

<section class="page narrow">
  <a class="crumb" href="#/bots"><i class="bi bi-chevron-left" aria-hidden="true"></i>Bots</a>
  <div class="page-head">
    <div>
      <h1>Novo bot</h1>
      <p>Envie o .zip do projeto. A linguagem e o arquivo de entrada são detectados; confira antes de criar.</p>
    </div>
  </div>

  {#if !upload}
    <ZipDrop onuploaded={onUploaded} />
  {:else}
    <form class="form" onsubmit={submit} novalidate>
      <div class="file panel">
        <span class="file-icon" aria-hidden="true">
          <i class="bi {det.ambiguous ? 'bi-file-earmark-zip' : languageIcon(det.language)}"></i>
        </span>
        <div class="file-text">
          <p class="fname">{upload.fileName}</p>
          <p class="muted small">
            {upload.fileCount === 1 ? '1 arquivo' : `${upload.fileCount} arquivos`}.
            {det.ambiguous ? 'Tem package.json e requirements.txt.' : `${languageLabel(det.language)} detectado.`}
          </p>
        </div>
        <button class="btn btn-sm btn-ghost" type="button" onclick={restart} disabled={sending}>
          <i class="bi bi-arrow-repeat" aria-hidden="true"></i>Trocar arquivo
        </button>
      </div>

      {#if det.warnings?.length}
        <div class="note-warn">
          <ul class="warnings">
            {#each det.warnings as w, i (i)}<li>{w}</li>{/each}
          </ul>
        </div>
      {/if}

      <fieldset class="panel group" disabled={sending}>
        <legend><i class="bi bi-robot" aria-hidden="true"></i>Bot</legend>
        <div class="field">
          <label for="nb-name">Nome</label>
          <input id="nb-name" class="input" maxlength="40" required bind:value={name} />
        </div>
        {#if det.ambiguous}
          <div class="field">
            <label for="nb-lang">Linguagem</label>
            <select id="nb-lang" class="input" required bind:value={language} aria-invalid={error && !language ? 'true' : undefined}>
              <option value="" disabled>Escolha…</option>
              <option value="node">Node.js</option>
              <option value="python">Python</option>
            </select>
            <p class="hint">O zip tem arquivos das duas linguagens. Qual delas roda o bot?</p>
          </div>
        {/if}
        <div class="field">
          <label for="nb-entry">Arquivo de entrada</label>
          <input id="nb-entry" class="input mono" spellcheck="false" maxlength="255" required bind:value={entry} />
          <p class="hint">O arquivo que liga o bot, relativo à pasta do projeto.</p>
        </div>
      </fieldset>

      <fieldset class="panel group" disabled={sending}>
        <legend><i class="bi bi-hdd-rack" aria-hidden="true"></i>Onde roda</legend>
        <div class="field mem">
          <label for="nb-mem">Limite de RAM (MB)</label>
          <input id="nb-mem" class="input num" type="number" min="32" max="900" step="16" required bind:value={memoryMb} />
          {#if heavy}
            <p class="hint suggest">Sugestão: 256 MB (usa voz/imagens)</p>
          {:else}
            <p class="hint">Entre 32 e 900 MB. 128 MB servem para a maioria dos bots.</p>
          {/if}
        </div>

        <fieldset
          class="machines"
          bind:this={machinePicker}
          class:invalid={!!nodeError}
          aria-describedby={nodeError ? 'nb-node-err' : 'nb-node-hint'}
        >
          <legend class="label">Máquina</legend>
          <div class="opts">
            <label class="opt">
              <input class="sr-only" type="radio" name="nb-node" value="auto" bind:group={nodeId} />
              <span class="auto-mark" aria-hidden="true"><i class="bi bi-stars"></i></span>
              <span class="opt-text">
                <strong>Automático</strong>
                <span>Mais RAM livre</span>
              </span>
              <i class="bi bi-check-circle-fill tick" aria-hidden="true"></i>
            </label>
            {#each nodes as n (n.id)}
              <label class="opt" class:off={!n.online}>
                <input class="sr-only" type="radio" name="nb-node" value={n.id} disabled={!n.online} bind:group={nodeId} />
                <NodeMark node={n} size="sm" />
                <span class="opt-text">
                  <strong>{n.name}</strong>
                  <span class="num">
                    {n.online ? `${formatMB(n.reservedMb)} reservados de ${formatMB(n.totalMb)}` : 'offline'}
                  </span>
                </span>
                <i class="bi bi-check-circle-fill tick" aria-hidden="true"></i>
              </label>
            {/each}
          </div>
        </fieldset>
        {#if nodeError}
          <p class="form-error" id="nb-node-err" role="alert">{nodeError} Escolha uma máquina.</p>
        {:else}
          <p class="hint" id="nb-node-hint">Automático escolhe a máquina online com mais RAM livre.</p>
        {/if}
        {#if nodesError}<p class="hint">{nodesError}</p>{/if}
      </fieldset>

      <fieldset class="panel group" disabled={sending}>
        <legend><i class="bi bi-key" aria-hidden="true"></i>Variáveis de ambiente</legend>
        <EnvEditor bind:rows={envRows} disabled={sending} />
      </fieldset>

      {#if error}<p class="form-error" role="alert">{error}</p>{/if}

      <div class="actions">
        <a class="btn btn-ghost" href="#/bots">Cancelar</a>
        <button class="btn btn-primary" type="submit" disabled={sending}>
          <i class="bi bi-rocket-takeoff" aria-hidden="true"></i>{sending ? 'Criando…' : 'Criar bot'}
        </button>
      </div>
    </form>
  {/if}
</section>

<style>
  .narrow {
    max-width: 820px;
  }
  .form {
    display: grid;
    gap: 16px;
  }
  .file {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 14px 16px;
  }
  .file-icon {
    display: grid;
    place-items: center;
    flex: none;
    width: 40px;
    height: 40px;
    border: 1px solid var(--border-strong);
    border-radius: 11px;
    background: var(--raised);
    font-size: 1.15rem;
  }
  .file-text {
    flex: 1;
    min-width: 0;
  }
  .fname {
    font-weight: 600;
    overflow-wrap: anywhere;
  }
  .small {
    font-size: 0.85rem;
  }
  .warnings {
    margin: 0;
    padding-left: 18px;
  }
  .group {
    display: grid;
    gap: 16px;
    margin: 0;
    padding: 20px;
    min-width: 0;
  }
  .group > legend {
    display: flex;
    align-items: center;
    gap: 8px;
    float: left;
    margin-bottom: 2px;
    font-weight: 650;
  }
  .group > legend .bi {
    color: var(--muted);
  }
  .mem {
    max-width: 280px;
  }
  .mono {
    font-family: var(--mono);
    font-size: 0.85rem;
  }
  .suggest {
    color: var(--warn-ink);
  }
  .machines {
    display: grid;
    gap: 8px;
    min-width: 0;
    margin: 0;
    padding: 0;
    border: 0;
  }
  .machines legend {
    float: left;
    margin-bottom: 8px;
  }
  .opts {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
    gap: 8px;
    clear: both;
  }
  .opt {
    display: flex;
    align-items: center;
    gap: 12px;
    min-width: 0;
    padding: 10px 12px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
    cursor: pointer;
    transition:
      border-color var(--t-fast),
      background var(--t-fast);
  }
  .opt:hover {
    border-color: var(--border-strong);
  }
  .opt:has(input:checked) {
    border-color: var(--text);
    background: var(--raised);
  }
  .opt:has(input:focus-visible) {
    outline: 2px solid var(--text);
    outline-offset: 2px;
  }
  .opt.off {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .machines.invalid .opt {
    border-color: rgb(239 68 68 / 0.45);
  }
  .auto-mark {
    display: grid;
    place-items: center;
    flex: none;
    width: 28px;
    height: 28px;
    border: 1px solid var(--border-strong);
    border-radius: 8px;
    background: var(--raised);
    font-size: 0.85rem;
  }
  .opt-text {
    display: grid;
    flex: 1;
    min-width: 0;
    line-height: 1.35;
  }
  .opt-text strong,
  .opt-text span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .opt-text strong {
    font-size: 0.9rem;
    font-weight: 600;
  }
  .opt-text span {
    color: var(--muted);
    font-size: 0.78rem;
  }
  .tick {
    color: var(--text);
    opacity: 0;
    transform: scale(0.6);
    transition:
      opacity var(--t-fast),
      transform var(--t) var(--ease);
  }
  .opt:has(input:checked) .tick {
    opacity: 1;
    transform: none;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
</style>
