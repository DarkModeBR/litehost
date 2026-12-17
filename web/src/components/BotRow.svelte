<script>
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.js'
  import { formatMB, formatPercent, languageLabel, statusTone } from '../lib/format.js'
  import StatusBadge from './StatusBadge.svelte'
  import UsageBar from './UsageBar.svelte'

  // status: what to display (already "offline" when the machine is down).
  // metric: this bot's entry from its machine's latest metrics, if any.
  let { bot, status, metric } = $props()

  let pending = $state('') // start | stop | restart

  const tone = $derived(statusTone(status))
  const live = $derived(status === 'running' || status === 'restarting')
  const usedMB = $derived(live && metric ? metric.memBytes / 1048576 : null)
  const offline = $derived(status === 'offline')
  const installing = $derived(status === 'installing')

  const VERB = { start: 'Ligando…', stop: 'Desligando…', restart: 'Reiniciando…' }

  async function act(action) {
    pending = action
    try {
      await api('POST', `/api/bots/${bot.id}/${action}`)
    } catch (e) {
      if (e.status !== 401) toast.error(`${bot.name}: ${e.message}`)
    } finally {
      pending = ''
    }
  }
</script>

<li class="row {tone}">
  <div class="name">
    <a href="#/bots/{bot.id}">{bot.name}</a>
    <span class="sub">{languageLabel(bot.language)}</span>
  </div>

  <div class="cell node">
    <span class="k">Máquina</span>
    <span class="v">{bot.nodeName || '—'}</span>
  </div>

  <div class="status"><StatusBadge {status} /></div>

  <div class="ram">
    <UsageBar
      compact
      label="RAM"
      value={usedMB}
      max={bot.memoryMb}
      detail="{formatMB(Math.round(usedMB ?? 0))} de {formatMB(bot.memoryMb)}"
      emptyText="limite de {formatMB(bot.memoryMb)}"
    />
  </div>

  <div class="cell cpu">
    <span class="k">CPU</span>
    <span class="v num">{live && metric ? formatPercent(metric.cpuPercent) : '—'}</span>
  </div>

  <div class="actions" title={offline ? 'A máquina está offline' : undefined}>
    {#if live}
      <button class="btn btn-sm" type="button" disabled={!!pending || offline} onclick={() => act('stop')}>
        {pending === 'stop' ? VERB.stop : 'Desligar'}
      </button>
    {:else}
      <button class="btn btn-sm" type="button" disabled={!!pending || offline || installing} onclick={() => act('start')}>
        {pending === 'start' ? VERB.start : 'Ligar'}
      </button>
    {/if}
    <button class="btn btn-sm" type="button" disabled={!!pending || offline || installing} onclick={() => act('restart')}>
      {pending === 'restart' ? VERB.restart : 'Reiniciar'}
    </button>
  </div>
</li>

<style>
  .row {
    --edge: var(--idle);
    display: grid;
    grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr) 150px minmax(0, 1.4fr) 64px 184px;
    align-items: center;
    gap: 20px;
    padding: 14px 16px 14px 18px;
    border: 1px solid var(--line);
    border-radius: var(--r-md);
    background: var(--surface);
    box-shadow: inset 3px 0 0 var(--edge);
  }
  .row.ok { --edge: var(--ok); }
  .row.busy { --edge: var(--busy); }
  .row.bad { --edge: var(--bad); }
  .row.off { --edge: var(--off); }

  .name {
    display: grid;
    min-width: 0;
  }
  .name a {
    overflow: hidden;
    font-weight: 600;
    text-decoration: none;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .name a:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
  .sub,
  .k {
    font-size: 0.8rem;
    color: var(--muted);
  }
  .cell {
    display: grid;
    min-width: 0;
  }
  .v {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: 6px;
  }

  @container bots (max-width: 860px) {
    .row {
      grid-template-columns: minmax(0, 1fr) auto;
      grid-template-areas:
        'name status'
        'node cpu'
        'ram ram'
        'actions actions';
      gap: 12px 16px;
    }
    .name { grid-area: name; }
    .status { grid-area: status; justify-self: end; }
    .node { grid-area: node; }
    .cpu { grid-area: cpu; justify-self: end; text-align: right; }
    .ram { grid-area: ram; }
    .actions { grid-area: actions; justify-content: flex-start; }
  }
</style>
