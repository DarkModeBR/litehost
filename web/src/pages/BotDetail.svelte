<script>
  import { onMount, untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { botStatus, botJobs, nodeOnline, metrics, connected, primeBots, primeNodes, onBotJob, onNodeUpdated, seedBotJob } from '../lib/live.js'
  import { displayStatus, formatMB, formatPercent, languageIcon, languageLabel, statusTone } from '../lib/format.js'
  import { toast } from '../lib/toast.js'
  import StatusBadge from '../components/StatusBadge.svelte'
  import UsageBar from '../components/UsageBar.svelte'
  import Console from '../components/Console.svelte'
  import BotEnv from '../components/BotEnv.svelte'
  import BotSettings from '../components/BotSettings.svelte'
  import UpdateDialog from '../components/UpdateDialog.svelte'
  import BotVersions from '../components/BotVersions.svelte'
  import NodeMark from '../components/NodeMark.svelte'
  import BotBackups from '../components/BotBackups.svelte'
  import BotFiles from '../components/BotFiles.svelte'
  import MoveDialog from '../components/MoveDialog.svelte'
  import { jobLabel, jobText } from '../lib/backups.js'
  import { guardLeave, hasUnsaved } from '../lib/unsaved.js'

  let { id } = $props()

  let bot = $state(null)
  let node = $state(null) // the bot's machine, for its name, icon and colour
  let notFound = $state(false)
  let loadError = $state('')
  let tab = $state('console')
  let pending = $state('') // start | stop | restart
  let updateOpen = $state(false)
  let moveOpen = $state(false)
  let settingsKey = $state(0) // remount the settings form after an outside change

  const TABS = [
    { id: 'console', label: 'Console', icon: 'bi-terminal' },
    { id: 'files', label: 'Arquivos', icon: 'bi-folder2-open' },
    { id: 'backups', label: 'Backups', icon: 'bi-shield-check' },
    { id: 'env', label: 'Variáveis', icon: 'bi-key' },
    { id: 'versions', label: 'Versões', icon: 'bi-clock-history' },
    { id: 'settings', label: 'Configurações', icon: 'bi-sliders' },
  ]

  async function load() {
    try {
      const [b, nodes] = await Promise.all([api('GET', `/api/bots/${id}`), api('GET', '/api/nodes')])
      primeNodes(nodes)
      primeBots([b])
      seedBotJob(b.id, b.job ?? '')
      bot = b
      node = nodes.find((n) => n.id === b.nodeId) ?? null
      loadError = ''
    } catch (e) {
      if (e.status === 404) notFound = true
      else if (e.status !== 401) loadError = e.message
    }
  }

  async function loadNode() {
    try {
      const nodes = await api('GET', '/api/nodes')
      if (bot) node = nodes.find((n) => n.id === bot.nodeId) ?? null
    } catch {
      // The machine's look is decorative; the next full load retries.
    }
  }

  onMount(() => {
    load()
    const offNodes = onNodeUpdated((ids) => {
      if (bot && ids.includes(bot.nodeId)) loadNode()
    })
    // A restore or move may change the bot's machine: reload it when one ends.
    const offJob = onBotJob(id, (j) => {
      if ((j.job !== 'restore' && j.job !== 'move') || j.phase === 'running') return
      const what = j.job === 'move' ? 'A mudança de máquina' : 'A restauração'
      if (j.phase === 'done') toast.info(j.message || `${what} terminou.`)
      else toast.error(`${what} falhou: ${j.message || 'erro desconhecido.'}`)
      load()
      settingsKey++
    })
    return () => {
      offNodes()
      offJob()
    }
  })

  let wasConnected = false
  $effect(() => {
    const c = $connected
    if (c && !wasConnected && untrack(() => bot) !== null) load()
    wasConnected = c
  })

  const raw = $derived(bot ? ($botStatus[id] ?? bot.status) : null)
  const status = $derived(bot ? displayStatus(raw, $nodeOnline[bot.nodeId]) : null)
  const metric = $derived(bot ? $metrics[bot.nodeId]?.bots?.find((m) => m.botId === id) : null)
  const live = $derived(status === 'running' || status === 'restarting')
  const usedMB = $derived(live && metric ? metric.memBytes / 1048576 : null)
  const offline = $derived(status === 'offline')
  const installing = $derived(raw === 'installing')
  // A long operation running on the bot (backup, restore, move, rollback), from bot.job events.
  const job = $derived($botJobs[id]?.phase === 'running' ? $botJobs[id] : null)
  // While a restore or move runs, the bot's machine is about to change: commands wait.
  const relocating = $derived(job?.job === 'restore' || job?.job === 'move')

  const VERB = { start: 'Ligando…', stop: 'Desligando…', restart: 'Reiniciando…' }

  async function act(action) {
    pending = action
    try {
      await api('POST', `/api/bots/${id}/${action}`)
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
    } finally {
      pending = ''
    }
  }

  // Arquivos waits while a restore or move is changing the bot's files or machine.
  const tabDisabled = (id) => id === 'files' && relocating

  // Leaving the Arquivos tab would close an editor with unsaved edits: ask first.
  function selectTab(id, focus = false) {
    if (id === tab) return
    guardLeave(() => {
      tab = id
      if (focus) document.getElementById(`tab-${id}`)?.focus()
    })
  }

  // After an update or rollback starts, show its console, unless that would drop edits.
  function showConsole() {
    if (!hasUnsaved()) tab = 'console'
  }

  function onTabKey(e) {
    const tabs = TABS.filter((t) => !tabDisabled(t.id))
    const i = tabs.findIndex((t) => t.id === tab)
    let j = null
    if (e.key === 'ArrowRight') j = (i + 1) % tabs.length
    if (e.key === 'ArrowLeft') j = (i - 1 + tabs.length) % tabs.length
    if (e.key === 'Home') j = 0
    if (e.key === 'End') j = tabs.length - 1
    if (j === null) return
    e.preventDefault()
    selectTab(tabs[j].id, true)
  }

  function onSettingsChange(b) {
    if (b) {
      bot = b
      primeBots([b])
    } else {
      load()
    }
  }

  function onUpdated(b) {
    if (b) {
      bot = b
      primeBots([b])
    }
    showConsole()
    settingsKey++
    toast.info('Atualização iniciada. Acompanhe a instalação no console.')
  }

  function onRolledBack(b) {
    if (b) {
      bot = b
      primeBots([b])
    }
    showConsole()
    settingsKey++
    toast.info('Voltando a versão. Acompanhe a instalação no console.')
  }
</script>

<section class="page">
  <a class="crumb" href="#/bots"><i class="bi bi-chevron-left" aria-hidden="true"></i>Bots</a>

  {#if notFound}
    <div class="empty">
      <span class="icon" aria-hidden="true"><i class="bi bi-question-circle"></i></span>
      <h2>Bot não encontrado</h2>
      <p>Ele pode ter sido apagado.</p>
      <a class="btn" href="#/bots"><i class="bi bi-robot" aria-hidden="true"></i>Ir para os bots</a>
    </div>
  {:else if loadError}
    <div class="empty failed">
      <span class="icon" aria-hidden="true"><i class="bi bi-exclamation-triangle"></i></span>
      <h2>Não foi possível carregar o bot</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button>
    </div>
  {:else if !bot}
    <div class="head panel" role="status" aria-label="Carregando bot…">
      <div class="skeleton-row">
        <span class="skeleton" style="width: 48px; height: 48px; border-radius: 13px"></span>
        <div style="display: grid; gap: 10px; flex: 1">
          <span class="skeleton" style="width: 40%; height: 20px"></span>
          <span class="skeleton" style="width: 60%; height: 12px"></span>
        </div>
      </div>
      <span class="skeleton" style="height: 6px"></span>
      <span class="sr-only">Carregando bot…</span>
    </div>
  {:else}
    <header class="head panel {statusTone(status)}">
      <div class="title">
        <span class="lang" aria-hidden="true"><i class="bi {languageIcon(bot.language)}"></i></span>
        <div class="title-text">
          <div class="name-line">
            <h1>{bot.name}</h1>
            <StatusBadge {status} />
            {#if job}
              <span class="job" role="status" title={jobText(job)}>
                <span class="job-spin" aria-hidden="true"></span>
                <span class="job-text"><strong>{jobLabel(job.job)}</strong>{#if jobText(job)}<span class="muted"> · {jobText(job)}</span>{/if}</span>
              </span>
            {/if}
          </div>
          <dl class="facts">
            <div>
              <dt>Máquina</dt>
              <dd class="machine">
                {#if node}<NodeMark {node} size="xs" />{/if}
                {#if bot.nodeRemoved}
                  <span class="muted">Máquina removida</span>
                {:else}
                  <a href="#/machines">{node?.name || bot.nodeName || '—'}</a>
                {/if}
              </dd>
            </div>
            <div><dt>Linguagem</dt><dd>{languageLabel(bot.language)}</dd></div>
            <div><dt>Entrada</dt><dd class="mono">{bot.entry}</dd></div>
          </dl>
        </div>
      </div>

      <div class="gauges">
        <UsageBar
          label="RAM"
          icon="bi-memory"
          value={usedMB}
          max={bot.memoryMb}
          detail="{formatMB(Math.round(usedMB ?? 0))} de {formatMB(bot.memoryMb)}"
          emptyText="limite de {formatMB(bot.memoryMb)}"
        />
        <div class="cpu">
          <span class="k"><i class="bi bi-cpu" aria-hidden="true"></i>CPU</span>
          <span class="v num">{live && metric ? formatPercent(metric.cpuPercent) : '—'}</span>
        </div>
      </div>

      <div class="controls" title={offline ? 'A máquina está offline' : relocating ? `${jobLabel(job.job)} em andamento` : undefined}>
        {#if live}
          <button class="btn" type="button" disabled={!!pending || offline || relocating} onclick={() => act('stop')}>
            <i class="bi bi-stop-fill" aria-hidden="true"></i>{pending === 'stop' ? VERB.stop : 'Desligar'}
          </button>
        {:else}
          <button class="btn btn-primary" type="button" disabled={!!pending || offline || installing || relocating} onclick={() => act('start')}>
            <i class="bi bi-play-fill" aria-hidden="true"></i>{pending === 'start' ? VERB.start : 'Ligar'}
          </button>
        {/if}
        <button class="btn" type="button" disabled={!!pending || offline || installing || relocating} onclick={() => act('restart')}>
          <i class="bi bi-arrow-clockwise" class:spin={pending === 'restart'} aria-hidden="true"></i>{pending === 'restart' ? VERB.restart : 'Reiniciar'}
        </button>
        <button class="btn" type="button" disabled={offline || installing || relocating} onclick={() => (updateOpen = true)}>
          <i class="bi bi-cloud-arrow-up" aria-hidden="true"></i>Atualizar (novo zip)
        </button>
        <span class="spacer" aria-hidden="true"></span>
        <button class="btn" type="button" disabled={!!job || bot.nodeRemoved} title={job ? `${jobLabel(job.job)} em andamento` : bot.nodeRemoved ? 'A máquina deste bot foi removida: restaure um backup em outra máquina' : 'Levar o bot e os dados para outra máquina'} onclick={() => (moveOpen = true)}>
          <i class="bi bi-arrow-left-right" aria-hidden="true"></i>Mover
        </button>
      </div>
    </header>

    {#if bot.nodeRemoved}
      <div class="removed panel" role="note">
        <i class="bi bi-life-preserver" aria-hidden="true"></i>
        <div>
          <strong>A máquina deste bot foi removida do painel.</strong>
          <p>
            O bot continua aqui, com as variáveis e os backups, para você trazê-lo de volta: na aba Backups, use
            Restaurar e escolha outra máquina. Se não precisar mais dele, apague-o em Configurações.
          </p>
        </div>
        <button class="btn btn-sm" type="button" onclick={() => selectTab('backups')}>
          <i class="bi bi-shield-check" aria-hidden="true"></i>Ver backups
        </button>
      </div>
    {/if}

    <div class="tabs" role="tablist" aria-label="Seções do bot" tabindex="-1" onkeydown={onTabKey}>
      {#each TABS as t (t.id)}
        <button
          id="tab-{t.id}"
          type="button"
          role="tab"
          aria-selected={tab === t.id}
          aria-controls="panel-{t.id}"
          tabindex={tab === t.id ? 0 : -1}
          disabled={tabDisabled(t.id)}
          title={tabDisabled(t.id) ? 'Disponível quando a restauração ou a mudança de máquina terminar' : undefined}
          onclick={() => selectTab(t.id)}
        >
          <i class="bi {t.icon}" aria-hidden="true"></i>{t.label}
        </button>
      {/each}
    </div>

    <!-- The console stays mounted so switching tabs keeps its lines and subscription. -->
    <div id="panel-console" class="tabpanel" role="tabpanel" aria-labelledby="tab-console" hidden={tab !== 'console'}>
      <Console botId={id} nodeId={bot.nodeId} status={raw} />
    </div>
    {#if tab === 'files'}
      <div id="panel-files" class="tabpanel" role="tabpanel" aria-labelledby="tab-files">
        <BotFiles {bot} {offline} locked={relocating} {live} />
      </div>
    {:else if tab === 'env'}
      <div id="panel-env" class="tabpanel" role="tabpanel" aria-labelledby="tab-env">
        <BotEnv botId={id} locked={relocating} sitePort={bot.site?.enabled ? bot.site.port : 0} />
      </div>
    {:else if tab === 'backups'}
      <div id="panel-backups" class="tabpanel" role="tabpanel" aria-labelledby="tab-backups">
        <BotBackups {bot} {offline} />
      </div>
    {:else if tab === 'versions'}
      <div id="panel-versions" class="tabpanel" role="tabpanel" aria-labelledby="tab-versions">
        <BotVersions {bot} disabled={offline || installing || relocating} onrolledback={onRolledBack} />
      </div>
    {:else if tab === 'settings'}
      <div id="panel-settings" class="tabpanel" role="tabpanel" aria-labelledby="tab-settings">
        {#key settingsKey}
          <BotSettings {bot} {offline} busy={offline || installing} locked={relocating} onchange={onSettingsChange} />
        {/key}
      </div>
    {/if}

    <UpdateDialog bind:open={updateOpen} {bot} onupdated={onUpdated} />
    <MoveDialog bind:open={moveOpen} {bot} sourceOnline={!offline} onbackups={() => selectTab('backups')} />
  {/if}
</section>

<style>
  .removed {
    display: flex;
    align-items: flex-start;
    gap: 12px;
    padding: 14px 16px;
    border-color: rgb(245 158 11 / 0.3);
    font-size: 0.875rem;
  }
  .removed > .bi {
    margin-top: 2px;
    color: var(--warn-ink);
    font-size: 1.05rem;
  }
  .removed > div {
    flex: 1;
    min-width: 0;
  }
  .removed p {
    margin-top: 2px;
    color: var(--muted);
  }
  .head {
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(220px, 1fr);
    gap: 20px 32px;
    margin-bottom: 24px;
    padding: 22px 24px;
    border-radius: var(--r-lg);
    background:
      radial-gradient(120% 120% at 0% 0%, rgb(255 255 255 / 0.03), transparent 55%),
      var(--surface);
  }
  .head[role='status'] {
    grid-template-columns: minmax(0, 1fr);
  }
  .title {
    display: flex;
    align-items: flex-start;
    gap: 16px;
    min-width: 0;
  }
  .lang {
    display: grid;
    place-items: center;
    flex: none;
    width: 48px;
    height: 48px;
    border: 1px solid var(--border-strong);
    border-radius: 13px;
    background: var(--raised);
    font-size: 1.35rem;
  }
  .title-text {
    display: grid;
    gap: 12px;
    min-width: 0;
  }
  .name-line {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
  }
  h1 {
    overflow-wrap: anywhere;
  }
  .job {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    max-width: 100%;
    padding: 3px 11px 3px 9px;
    border: 1px solid rgb(59 130 246 / 0.25);
    border-radius: var(--r-pill);
    background: var(--busy-bg);
    color: var(--busy-ink);
    font-size: 0.78rem;
    animation: rise var(--t) var(--ease);
  }
  .job-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .job-text .muted {
    color: var(--busy-ink);
    opacity: 0.8;
  }
  .job-spin {
    flex: none;
    width: 11px;
    height: 11px;
    border: 2px solid rgb(96 165 250 / 0.3);
    border-top-color: var(--busy-ink);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  .facts {
    display: flex;
    flex-wrap: wrap;
    gap: 8px 28px;
    margin: 0;
  }
  .facts div {
    display: grid;
    min-width: 0;
  }
  dt {
    font-size: 0.75rem;
    color: var(--muted);
  }
  dd {
    margin: 0;
    font-size: 0.9rem;
    overflow-wrap: anywhere;
  }
  .machine {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }
  .machine a {
    text-decoration: none;
  }
  .machine a:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .mono {
    font-size: 0.84rem;
  }
  .gauges {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: end;
    gap: 24px;
  }
  .cpu {
    display: grid;
    text-align: right;
  }
  .k {
    display: inline-flex;
    align-items: center;
    justify-content: flex-end;
    gap: 6px;
    font-size: 0.8125rem;
    color: var(--muted);
  }
  .v {
    font-size: 1.2rem;
    font-weight: 600;
    letter-spacing: -0.02em;
  }
  .controls {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    padding-top: 18px;
    border-top: 1px solid var(--border);
  }
  .spacer {
    flex: 1;
  }
  .spin {
    animation: spin 0.9s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  .tabs {
    display: flex;
    gap: 4px;
    margin-bottom: 20px;
    padding: 4px;
    width: fit-content;
    max-width: 100%;
    overflow-x: auto;
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background: var(--surface);
  }
  .tabs button {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 7px 14px;
    border: 1px solid transparent;
    border-radius: var(--r-sm);
    background: none;
    color: var(--muted);
    font: inherit;
    font-size: 0.875rem;
    font-weight: 550;
    white-space: nowrap;
    cursor: pointer;
    transition:
      background var(--t-fast),
      color var(--t-fast);
  }
  .tabs button:hover {
    color: var(--text);
  }
  .tabs button:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
  .tabs button:hover:disabled {
    color: var(--muted);
  }
  .tabs button[aria-selected='true'] {
    border-color: var(--border-strong);
    background: var(--raised);
    color: var(--text);
  }
  .tabpanel {
    animation: rise var(--t) var(--ease);
  }
  @media (max-width: 960px) {
    .head {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  @media (max-width: 560px) {
    .head {
      padding: 18px 16px;
    }
    .lang {
      display: none;
    }
  }
</style>
