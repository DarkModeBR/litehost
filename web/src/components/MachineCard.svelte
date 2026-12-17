<script>
  import { onMount } from 'svelte'
  import { api } from '../lib/api.js'
  import { formatDate, formatGB, formatMB, formatPercent, since } from '../lib/format.js'
  import { removalText } from '../lib/nodes.js'
  import NodeMark from './NodeMark.svelte'
  import CopyText from './CopyText.svelte'
  import UsageBar from './UsageBar.svelte'

  // node: GET /api/nodes entry; online and m (NodeMetrics) come from the live stores.
  let { node, online, m, ondeleted, onedit } = $props()

  let confirming = $state(false)
  let busy = $state(false)
  let error = $state('')
  let typed = $state('')
  let dropBackups = $state(false) // also delete the bots' backups kept on other machines (off by default)
  let now = $state(Date.now())

  onMount(() => {
    const t = setInterval(() => (now = Date.now()), 30000)
    return () => clearInterval(t)
  })

  const totalMB = $derived(m?.memTotalMb || node.totalMb)
  // A machine that is gone can be removed together with its bots (R28; offline only).
  const withBots = $derived(!online && node.botCount > 0)
  // Bots of this machine with a backup on another one: kept by default, restorable elsewhere.
  const backedUp = $derived(Math.min(node.botCount, node.backedUpBots || 0))
  // lastSeen is stamped when the agent connects and when it drops.
  const seen = $derived(since(node.lastSeen, now))

  async function remove() {
    if (withBots && typed !== node.name) return
    busy = true
    error = ''
    try {
      await api('DELETE', `/api/nodes/${node.id}${withBots ? `?withBots=1${dropBackups ? '&dropBackups=1' : ''}` : ''}`)
      ondeleted?.()
    } catch (e) {
      error = e.message
    } finally {
      busy = false
    }
  }
</script>

<article class="card unit" class:offline={!online} aria-labelledby="node-{node.id}">
  <header>
    <NodeMark {node} size="lg" />
    <div class="title">
      <h2 id="node-{node.id}">
        {node.name}
        {#if node.isLocal}<span class="tag" title="Esta máquina também roda o painel"><i class="bi bi-window-sidebar" aria-hidden="true"></i>painel</span>{/if}
      </h2>
      {#if node.description}
        <p class="desc">{node.description}</p>
      {:else}
        <p class="desc muted">{node.hostname || 'Aguardando a primeira conexão'}</p>
      {/if}
    </div>
    <span class="state {online ? 'on' : 'off'}">
      <span class="dot {online ? 'ok pulse' : 'off'}" aria-hidden="true"></span>
      {online ? 'Online' : 'Offline'}
    </span>
  </header>

  <dl class="ids">
    <div>
      <dt><i class="bi bi-globe2" aria-hidden="true"></i>IP</dt>
      <dd><CopyText text={node.ip} label="Copiar IP de {node.name}" /></dd>
    </div>
    <div>
      <dt><i class="bi bi-person-badge" aria-hidden="true"></i>Conta</dt>
      <dd class="account" class:unset={!node.account} title={node.account ? undefined : 'Defina em Editar'}>
        {node.account || 'Não informada'}
      </dd>
    </div>
    {#if node.description && node.hostname}
      <div>
        <dt><i class="bi bi-pc-display" aria-hidden="true"></i>Host</dt>
        <dd class="mono host">{node.hostname}</dd>
      </div>
    {/if}
  </dl>

  {#if online}
    <div class="meters">
      <UsageBar
        label="RAM"
        icon="bi-memory"
        value={m?.memUsedMb ?? null}
        max={totalMB}
        detail="{formatMB(m?.memUsedMb)} de {formatMB(totalMB)}"
      />
      <UsageBar
        label={node.cpus ? `CPU (${node.cpus} ${node.cpus === 1 ? 'núcleo' : 'núcleos'})` : 'CPU'}
        icon="bi-cpu"
        value={m?.cpuPercent ?? null}
        max={100}
        detail={formatPercent(m?.cpuPercent)}
      />
      <UsageBar
        label="Disco"
        icon="bi-device-hdd"
        value={m?.diskUsedGb ?? null}
        max={m?.diskTotalGb}
        detail="{formatGB(m?.diskUsedGb)} de {formatGB(m?.diskTotalGb)}"
      />
    </div>
  {:else}
    <div class="down">
      <i class="bi bi-plug" aria-hidden="true"></i>
      <div>
        <strong>Máquina offline</strong>
        {#if node.lastSeen}
          <p>Os bots desta máquina aparecem como offline até ela voltar.</p>
        {:else}
          <p>O agente ainda não se conectou. Rode o comando de instalação nesta VPS.</p>
        {/if}
      </div>
    </div>
  {/if}

  <dl class="facts">
    <div><dt>Bots</dt><dd class="num">{node.botCount}</dd></div>
    <div>
      <dt>RAM reservada</dt>
      <dd class="num">{formatMB(node.reservedMb)}{node.totalMb ? ` de ${formatMB(node.totalMb)}` : ''}</dd>
    </div>
    <div><dt>Agente</dt><dd class="mono">{node.agentVersion || '—'}</dd></div>
    <div>
      <dt>{online ? 'Online' : 'Visto por último'}</dt>
      <dd title={node.lastSeen ? formatDate(node.lastSeen) : undefined}>{seen || '—'}</dd>
    </div>
  </dl>

  <footer>
    <button class="btn btn-sm" type="button" onclick={() => onedit?.(node)}>
      <i class="bi bi-pencil" aria-hidden="true"></i>Editar
    </button>
    {#if !confirming}
      <button class="btn btn-ghost btn-sm remove" type="button" onclick={() => { confirming = true; error = ''; typed = ''; dropBackups = false }}>
        <i class="bi bi-trash3" aria-hidden="true"></i>{withBots ? 'Remover máquina e seus bots' : 'Remover'}
      </button>
    {/if}
  </footer>

  {#if confirming}
    <div class="confirm" role="group" aria-label="Confirmar remoção">
      {#if withBots}
        {#each removalText(node, dropBackups) as text, i (i)}
          <p>{text}</p>
        {/each}
        {#if backedUp > 0}
          <label class="check">
            <input type="checkbox" bind:checked={dropBackups} disabled={busy} />
            <span>Apagar também os backups desses bots (guardados em outras máquinas)</span>
          </label>
        {/if}
        <label class="typed">
          <span>Digite <strong class="exact">{node.name}</strong> para confirmar</span>
          <input class="input" autocomplete="off" spellcheck="false" bind:value={typed} disabled={busy} />
        </label>
      {:else}
        <p>Remover <strong>{node.name}</strong>? A chave desta máquina deixa de valer e o agente não consegue mais se conectar.</p>
      {/if}
      {#if error}<p class="form-error" role="alert">{error}</p>{/if}
      <div class="buttons">
        <button class="btn btn-ghost btn-sm" type="button" onclick={() => (confirming = false)}>Cancelar</button>
        <button class="btn btn-danger btn-sm" type="button" disabled={busy || (withBots && typed !== node.name)} onclick={remove}>
          <i class="bi bi-trash3" aria-hidden="true"></i>
          {busy ? 'Removendo…' : withBots ? 'Remover máquina e seus bots' : 'Remover máquina'}
        </button>
      </div>
    </div>
  {/if}
</article>

<style>
  .unit {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 18px;
    align-content: start;
    padding: 20px;
  }
  header {
    display: flex;
    align-items: flex-start;
    gap: 14px;
  }
  .title {
    flex: 1;
    min-width: 0;
    padding-top: 2px;
  }
  h2 {
    font-size: 1.04rem;
    overflow-wrap: anywhere;
  }
  h2 .tag {
    margin-left: 6px;
    vertical-align: 2px;
  }
  .desc {
    display: -webkit-box;
    margin-top: 3px;
    overflow: hidden;
    color: var(--muted);
    font-size: 0.84rem;
    line-height: 1.45;
    overflow-wrap: anywhere;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
  }
  .state {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    flex: none;
    padding: 3px 10px 3px 9px;
    border: 1px solid rgb(34 197 94 / 0.2);
    border-radius: var(--r-pill);
    background: var(--ok-bg);
    color: var(--ok-ink);
    font-size: 0.78rem;
    font-weight: 600;
  }
  .state.off {
    border-color: rgb(115 115 115 / 0.22);
    background: var(--idle-bg);
    color: var(--idle-ink);
  }
  .ids {
    display: grid;
    gap: 6px;
    margin: 0;
    padding: 10px 12px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
  }
  .ids div {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    min-height: 28px;
  }
  .ids dt {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    color: var(--muted);
    font-size: 0.8125rem;
  }
  .ids dd {
    display: flex;
    justify-content: flex-end;
    min-width: 0;
    margin: 0;
  }
  .account {
    overflow: hidden;
    font-size: 0.84rem;
    font-weight: 550;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .account.unset {
    color: var(--muted);
    font-weight: 400;
  }
  .host {
    overflow: hidden;
    font-size: 0.82rem;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .meters {
    display: grid;
    gap: 14px;
  }
  .down {
    display: flex;
    gap: 12px;
    padding: 12px 14px;
    border: 1px dashed var(--border-strong);
    border-radius: var(--r-sm);
    font-size: 0.875rem;
  }
  .down .bi {
    margin-top: 2px;
    color: var(--muted);
    font-size: 1.05rem;
  }
  .down p {
    margin-top: 2px;
    color: var(--muted);
  }
  .facts {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px 16px;
    margin: 0;
  }
  .facts div {
    min-width: 0;
  }
  dt {
    font-size: 0.75rem;
    color: var(--muted);
  }
  .facts dd {
    margin: 2px 0 0;
    overflow: hidden;
    font-size: 0.9rem;
    font-weight: 550;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .facts dd.mono {
    font-size: 0.82rem;
  }
  footer {
    display: flex;
    align-items: center;
    gap: 8px;
    padding-top: 14px;
    border-top: 1px solid var(--border);
  }
  .remove {
    margin-left: auto;
  }
  .remove:hover:not(:disabled) {
    color: var(--bad-ink);
  }
  .confirm {
    display: grid;
    gap: 10px;
    padding: 14px;
    border: 1px solid rgb(239 68 68 / 0.3);
    border-radius: var(--r-sm);
    background: rgb(239 68 68 / 0.06);
    font-size: 0.875rem;
    animation: rise var(--t) var(--ease);
  }
  .typed {
    display: grid;
    gap: 6px;
  }
  .check {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    cursor: pointer;
  }
  .check input {
    margin-top: 3px;
  }
  .exact {
    font-family: var(--mono);
    font-weight: 600;
    user-select: all;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: 8px;
  }
</style>
