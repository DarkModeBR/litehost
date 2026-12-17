<script>
  // Novo bot: drop the zip → form pre-filled from the server's detection → POST /api/bots.
  import { onMount, tick } from 'svelte'
  import { api } from '../lib/api.js'
  import { navigate } from '../lib/router.js'
  import { rowsToEnv } from '../lib/checks.js'
  import { languageLabel, formatMB } from '../lib/format.js'
  import { toast } from '../lib/toast.js'
  import ZipDrop from '../components/ZipDrop.svelte'
  import EnvEditor from '../components/EnvEditor.svelte'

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
  let machineSelect = $state(null)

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

  onMount(loadNodes)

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
        await tick() // the fieldset must be enabled again before the select can take focus
        machineSelect?.focus()
      } else {
        error = err.message
      }
    }
  }
</script>

<section class="page narrow">
  <a class="crumb" href="#/bots">Bots</a>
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
        <div>
          <p class="fname">{upload.fileName}</p>
          <p class="muted small">
            {upload.fileCount === 1 ? '1 arquivo' : `${upload.fileCount} arquivos`}.
            {det.ambiguous ? 'Tem package.json e requirements.txt.' : `${languageLabel(det.language)} detectado.`}
          </p>
        </div>
        <button class="btn btn-sm btn-ghost" type="button" onclick={restart} disabled={sending}>Trocar arquivo</button>
      </div>

      {#if det.warnings?.length}
        <ul class="warnings">
          {#each det.warnings as w, i (i)}<li>{w}</li>{/each}
        </ul>
      {/if}

      <fieldset class="panel group" disabled={sending}>
        <legend>Bot</legend>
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
        <legend>Onde roda</legend>
        <div class="two">
          <div class="field">
            <label for="nb-mem">Limite de RAM (MB)</label>
            <input id="nb-mem" class="input num" type="number" min="32" max="900" step="16" required bind:value={memoryMb} />
            {#if heavy}
              <p class="hint suggest">Sugestão: 256 MB (usa voz/imagens)</p>
            {:else}
              <p class="hint">Entre 32 e 900 MB. 128 MB servem para a maioria dos bots.</p>
            {/if}
          </div>
          <div class="field">
            <label for="nb-node">Máquina</label>
            <select
              id="nb-node"
              class="input"
              bind:this={machineSelect}
              bind:value={nodeId}
              aria-invalid={nodeError ? 'true' : undefined}
              aria-describedby={nodeError ? 'nb-node-err' : 'nb-node-hint'}
            >
              <option value="auto">Automático</option>
              {#each nodes as n (n.id)}
                <option value={n.id} disabled={!n.online}>
                  {n.name}{n.online ? ` (${formatMB(n.reservedMb)} reservados de ${formatMB(n.totalMb)})` : ' (offline)'}
                </option>
              {/each}
            </select>
            {#if nodeError}
              <p class="form-error" id="nb-node-err" role="alert">{nodeError} Escolha uma máquina.</p>
            {:else}
              <p class="hint" id="nb-node-hint">Automático escolhe a máquina online com mais RAM livre.</p>
            {/if}
            {#if nodesError}<p class="hint">{nodesError}</p>{/if}
          </div>
        </div>
      </fieldset>

      <fieldset class="panel group" disabled={sending}>
        <legend>Variáveis de ambiente</legend>
        <EnvEditor bind:rows={envRows} disabled={sending} />
      </fieldset>

      {#if error}<p class="form-error" role="alert">{error}</p>{/if}

      <div class="actions">
        <a class="btn btn-ghost" href="#/bots">Cancelar</a>
        <button class="btn btn-primary" type="submit" disabled={sending}>
          {sending ? 'Criando…' : 'Criar bot'}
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
    justify-content: space-between;
    align-items: center;
    gap: 12px;
    padding: 14px 16px;
    box-shadow: inset 3px 0 0 var(--meter);
  }
  .fname {
    font-weight: 600;
    overflow-wrap: anywhere;
  }
  .small {
    font-size: 0.86rem;
  }
  .warnings {
    margin: 0;
    padding: 10px 12px 10px 30px;
    border: 1px solid #6a5420;
    border-radius: var(--r-sm);
    background: #2a2414;
    color: #fde68a;
    font-size: 0.88rem;
  }
  .group {
    display: grid;
    gap: 14px;
    margin: 0;
    padding: 18px 20px 20px;
    min-width: 0;
  }
  .group legend {
    float: left;
    margin-bottom: 2px;
    font-weight: 650;
  }
  .two {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1.3fr);
    gap: 14px;
  }
  .mono {
    font-family: var(--mono);
    font-size: 0.9rem;
  }
  .suggest {
    color: #fde68a;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
  @media (max-width: 640px) {
    .two {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
