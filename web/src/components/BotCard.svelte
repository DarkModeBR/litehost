<script>
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.js'
  import { formatMB, formatPercent, languageIcon, languageLabel, statusTone } from '../lib/format.js'
  import StatusBadge from './StatusBadge.svelte'
  import UsageBar from './UsageBar.svelte'
  import NodeMark from './NodeMark.svelte'

  // status: what to display (already "offline" when the machine is down).
  // metric: this bot's entry from its machine's latest metrics, if any. node: its machine, if known.
  let { bot, status, metric, node = null } = $props()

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

<li class="card bot {tone}">
  <div class="top">
    <span class="lang" title={languageLabel(bot.language)} aria-hidden="true"><i class="bi {languageIcon(bot.language)}"></i></span>
    <div class="name">
      <!-- The whole card is the link target; buttons sit above it. -->
      <a href="#/bots/{bot.id}" class="stretch">{bot.name}</a>
      <span class="sub">{languageLabel(bot.language)}</span>
    </div>
    <StatusBadge {status} />
  </div>

  <div class="where">
    <span class="machine">
      <NodeMark node={node ?? {}} size="xs" />
      <span class="v">{bot.nodeRemoved ? 'Máquina removida' : node?.name || bot.nodeName || '—'}</span>
    </span>
    <span class="cpu num"><i class="bi bi-cpu" aria-hidden="true"></i>{live && metric ? formatPercent(metric.cpuPercent) : '—'}</span>
  </div>

  <UsageBar
    compact
    label="RAM"
    value={usedMB}
    max={bot.memoryMb}
    detail="{formatMB(Math.round(usedMB ?? 0))} de {formatMB(bot.memoryMb)}"
    emptyText="limite de {formatMB(bot.memoryMb)}"
  />

  <div class="actions" title={offline ? 'A máquina está offline' : undefined}>
    {#if live}
      <button class="btn btn-sm" type="button" disabled={!!pending || offline} onclick={() => act('stop')}>
        <i class="bi bi-stop-fill" aria-hidden="true"></i>{pending === 'stop' ? VERB.stop : 'Desligar'}
      </button>
    {:else}
      <button class="btn btn-sm" type="button" disabled={!!pending || offline || installing} onclick={() => act('start')}>
        <i class="bi bi-play-fill" aria-hidden="true"></i>{pending === 'start' ? VERB.start : 'Ligar'}
      </button>
    {/if}
    <button class="btn btn-sm" type="button" disabled={!!pending || offline || installing} onclick={() => act('restart')}>
      <i class="bi bi-arrow-clockwise" class:spin={pending === 'restart'} aria-hidden="true"></i>{pending === 'restart' ? VERB.restart : 'Reiniciar'}
    </button>
    <span class="open" aria-hidden="true"><i class="bi bi-chevron-right"></i></span>
  </div>
</li>

<style>
  .bot {
    position: relative;
    display: grid;
    gap: 16px;
    padding: 18px 18px 16px;
  }
  .top {
    display: flex;
    align-items: center;
    gap: 12px;
  }
  .lang {
    display: grid;
    place-items: center;
    flex: none;
    width: 40px;
    height: 40px;
    border: 1px solid var(--border-strong);
    border-radius: 11px;
    background: var(--raised);
    color: var(--text);
    font-size: 1.1rem;
  }
  .name {
    display: grid;
    flex: 1;
    min-width: 0;
  }
  .name a {
    overflow: hidden;
    font-weight: 600;
    text-decoration: none;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* The name's link covers the card, so a click anywhere opens the bot. */
  .stretch::after {
    content: '';
    position: absolute;
    inset: 0;
    z-index: 0;
    border-radius: inherit;
  }
  .stretch:focus-visible {
    outline: none;
  }
  .stretch:focus-visible::after {
    outline: 2px solid var(--text);
    outline-offset: 2px;
    border-radius: var(--r-md);
  }
  .sub {
    font-size: 0.8rem;
    color: var(--muted);
  }
  .where {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    font-size: 0.84rem;
  }
  .machine {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    color: var(--muted);
  }
  .v {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .cpu {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--muted);
  }
  /* Above the card link only where the buttons are; the gaps and the chevron open the bot. */
  .actions {
    position: relative;
    z-index: 1;
    pointer-events: none;
    display: flex;
    align-items: center;
    gap: 6px;
    padding-top: 14px;
    border-top: 1px solid var(--border);
  }
  .actions .btn {
    pointer-events: auto;
  }
  .open {
    margin-left: auto;
    color: var(--faint);
    transition:
      transform var(--t) var(--ease),
      color var(--t);
  }
  .bot:hover .open {
    color: var(--text);
    transform: translateX(3px);
  }
  .spin {
    animation: spin 0.9s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
</style>
