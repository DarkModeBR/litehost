<script>
  import { onMount, untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { botStatus, nodeOnline, metrics, connected, primeBots, primeNodes } from '../lib/live.js'
  import { displayStatus, formatMB, formatPercent, languageLabel, statusTone } from '../lib/format.js'
  import { toast } from '../lib/toast.js'
  import StatusBadge from '../components/StatusBadge.svelte'
  import UsageBar from '../components/UsageBar.svelte'
  import Console from '../components/Console.svelte'
  import BotEnv from '../components/BotEnv.svelte'
  import BotSettings from '../components/BotSettings.svelte'
  import UpdateDialog from '../components/UpdateDialog.svelte'

  let { id } = $props()

  let bot = $state(null)
  let notFound = $state(false)
  let loadError = $state('')
  let tab = $state('console')
  let pending = $state('') // start | stop | restart
  let updateOpen = $state(false)
  let settingsKey = $state(0) // remount the settings form after an outside change

  const TABS = [
    { id: 'console', label: 'Console' },
    { id: 'env', label: 'Variáveis' },
    { id: 'settings', label: 'Configurações' },
  ]

  async function load() {
    try {
      const [b, nodes] = await Promise.all([api('GET', `/api/bots/${id}`), api('GET', '/api/nodes')])
      primeNodes(nodes)
      primeBots([b])
      bot = b
      loadError = ''
    } catch (e) {
      if (e.status === 404) notFound = true
      else if (e.status !== 401) loadError = e.message
    }
  }

  onMount(load)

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

  function onTabKey(e) {
    const i = TABS.findIndex((t) => t.id === tab)
    let j = null
    if (e.key === 'ArrowRight') j = (i + 1) % TABS.length
    if (e.key === 'ArrowLeft') j = (i - 1 + TABS.length) % TABS.length
    if (e.key === 'Home') j = 0
    if (e.key === 'End') j = TABS.length - 1
    if (j === null) return
    e.preventDefault()
    tab = TABS[j].id
    document.getElementById(`tab-${tab}`)?.focus()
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
    tab = 'console'
    settingsKey++
    toast.info('Atualização iniciada. Acompanhe a instalação no console.')
  }
</script>

<section class="page">
  <a class="crumb" href="#/bots">Bots</a>

  {#if notFound}
    <div class="empty">
      <h2>Bot não encontrado</h2>
      <p>Ele pode ter sido apagado.</p>
      <a class="btn" href="#/bots">Ir para os bots</a>
    </div>
  {:else if loadError}
    <div class="empty">
      <h2>Não foi possível carregar o bot</h2>
      <p>{loadError}</p>
      <button class="btn" type="button" onclick={load}>Tentar de novo</button>
    </div>
  {:else if !bot}
    <p class="loading" role="status">Carregando bot…</p>
  {:else}
    <header class="head {statusTone(status)}">
      <div class="title">
        <div class="name-line">
          <h1>{bot.name}</h1>
          <StatusBadge {status} />
        </div>
        <dl class="facts">
          <div><dt>Máquina</dt><dd>{bot.nodeName || '—'}</dd></div>
          <div><dt>Linguagem</dt><dd>{languageLabel(bot.language)}</dd></div>
          <div><dt>Entrada</dt><dd class="mono">{bot.entry}</dd></div>
        </dl>
      </div>

      <div class="gauges">
        <UsageBar
          label="RAM"
          value={usedMB}
          max={bot.memoryMb}
          detail="{formatMB(Math.round(usedMB ?? 0))} de {formatMB(bot.memoryMb)}"
          emptyText="limite de {formatMB(bot.memoryMb)}"
        />
        <div class="cpu">
          <span class="k">CPU</span>
          <span class="v num">{live && metric ? formatPercent(metric.cpuPercent) : '—'}</span>
        </div>
      </div>

      <div class="controls" title={offline ? 'A máquina está offline' : undefined}>
        {#if live}
          <button class="btn" type="button" disabled={!!pending || offline} onclick={() => act('stop')}>
            {pending === 'stop' ? VERB.stop : 'Desligar'}
          </button>
        {:else}
          <button class="btn" type="button" disabled={!!pending || offline || installing} onclick={() => act('start')}>
            {pending === 'start' ? VERB.start : 'Ligar'}
          </button>
        {/if}
        <button class="btn" type="button" disabled={!!pending || offline || installing} onclick={() => act('restart')}>
          {pending === 'restart' ? VERB.restart : 'Reiniciar'}
        </button>
        <button class="btn" type="button" disabled={offline || installing} onclick={() => (updateOpen = true)}>
          Atualizar (novo zip)
        </button>
      </div>
    </header>

    <div class="tabs" role="tablist" aria-label="Seções do bot" tabindex="-1" onkeydown={onTabKey}>
      {#each TABS as t (t.id)}
        <button
          id="tab-{t.id}"
          type="button"
          role="tab"
          aria-selected={tab === t.id}
          aria-controls="panel-{t.id}"
          tabindex={tab === t.id ? 0 : -1}
          onclick={() => (tab = t.id)}
        >
          {t.label}
        </button>
      {/each}
    </div>

    <!-- The console stays mounted so switching tabs keeps its lines and subscription. -->
    <div id="panel-console" role="tabpanel" aria-labelledby="tab-console" hidden={tab !== 'console'}>
      <Console botId={id} nodeId={bot.nodeId} status={raw} />
    </div>
    {#if tab === 'env'}
      <div id="panel-env" role="tabpanel" aria-labelledby="tab-env">
        <BotEnv botId={id} />
      </div>
    {:else if tab === 'settings'}
      <div id="panel-settings" role="tabpanel" aria-labelledby="tab-settings">
        {#key settingsKey}
          <BotSettings {bot} {offline} busy={offline || installing} onchange={onSettingsChange} />
        {/key}
      </div>
    {/if}

    <UpdateDialog bind:open={updateOpen} {bot} onupdated={onUpdated} />
  {/if}
</section>

<style>
  .head {
    --edge: var(--idle);
    display: grid;
    grid-template-columns: minmax(0, 1.4fr) minmax(220px, 1fr);
    gap: 18px 32px;
    margin-bottom: 24px;
    padding: 20px 22px 20px 24px;
    border: 1px solid var(--line);
    border-radius: var(--r-md);
    background: var(--surface);
    box-shadow: inset 3px 0 0 var(--edge);
  }
  .head.ok { --edge: var(--ok); }
  .head.busy { --edge: var(--busy); }
  .head.bad { --edge: var(--bad); }
  .head.off { --edge: var(--off); }

  .title {
    display: grid;
    gap: 12px;
    min-width: 0;
  }
  .name-line {
    display: flex;
    align-items: center;
    gap: 14px;
    flex-wrap: wrap;
  }
  h1 {
    overflow-wrap: anywhere;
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
    font-size: 0.8rem;
    color: var(--muted);
  }
  dd {
    margin: 0;
    overflow-wrap: anywhere;
  }
  .mono {
    font-family: var(--mono);
    font-size: 0.9rem;
  }
  .gauges {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: end;
    gap: 20px;
  }
  .cpu {
    display: grid;
    text-align: right;
  }
  .k {
    font-size: 0.8rem;
    color: var(--muted);
  }
  .v {
    font-size: 1.15rem;
    font-weight: 600;
  }
  .controls {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    padding-top: 16px;
    border-top: 1px solid var(--line);
  }
  .tabs {
    display: flex;
    gap: 4px;
    margin-bottom: 18px;
    border-bottom: 1px solid var(--line);
  }
  .tabs button {
    margin-bottom: -1px;
    padding: 10px 14px;
    border: 0;
    border-bottom: 2px solid transparent;
    background: none;
    color: var(--muted);
    font: inherit;
    font-weight: 550;
    cursor: pointer;
  }
  .tabs button:hover {
    color: var(--text);
  }
  .tabs button[aria-selected='true'] {
    border-bottom-color: var(--text);
    color: var(--text);
  }
  @media (max-width: 960px) {
    .head {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
