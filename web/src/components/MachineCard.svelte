<script>
  import { api } from '../lib/api.js'
  import { formatDate, formatGB, formatMB, formatPercent } from '../lib/format.js'
  import StatusBadge from './StatusBadge.svelte'
  import UsageBar from './UsageBar.svelte'

  // node: GET /api/nodes entry; online and m (NodeMetrics) come from the live stores.
  let { node, online, m, ondeleted } = $props()

  let confirming = $state(false)
  let busy = $state(false)
  let error = $state('')
  let typed = $state('')

  const totalMB = $derived(m?.memTotalMb || node.totalMb)
  // A machine that is gone can be removed together with its bots (R28; offline only).
  const withBots = $derived(!online && node.botCount > 0)

  async function remove() {
    if (withBots && typed !== node.name) return
    busy = true
    error = ''
    try {
      await api('DELETE', `/api/nodes/${node.id}${withBots ? '?withBots=1' : ''}`)
      ondeleted?.()
    } catch (e) {
      error = e.message
    } finally {
      busy = false
    }
  }
</script>

<article class="unit" class:offline={!online} aria-labelledby="node-{node.id}">
  <header>
    <span class="led {online ? 'ok' : 'off'}" aria-hidden="true"></span>
    <div class="title">
      <h2 id="node-{node.id}">{node.name}</h2>
      <p class="muted">{node.hostname || 'Aguardando a primeira conexão'}</p>
    </div>
    <StatusBadge status={online ? 'running' : 'offline'} />
  </header>

  {#if online}
    <div class="meters">
      <UsageBar
        label="RAM"
        value={m?.memUsedMb ?? null}
        max={totalMB}
        detail="{formatMB(m?.memUsedMb)} de {formatMB(totalMB)}"
      />
      <UsageBar label="CPU" value={m?.cpuPercent ?? null} max={100} detail={formatPercent(m?.cpuPercent)} />
      <UsageBar
        label="Disco"
        value={m?.diskUsedGb ?? null}
        max={m?.diskTotalGb}
        detail="{formatGB(m?.diskUsedGb)} de {formatGB(m?.diskTotalGb)}"
      />
    </div>
  {:else}
    <div class="down">
      <strong>Máquina offline</strong>
      {#if node.lastSeen}
        <p>Visto por último em {formatDate(node.lastSeen)}. Os bots desta máquina aparecem como offline até ela voltar.</p>
      {:else}
        <p>O agente ainda não se conectou. Rode o comando de instalação nesta VPS.</p>
      {/if}
    </div>
  {/if}

  <dl class="facts">
    <div><dt>Bots</dt><dd class="num">{node.botCount}</dd></div>
    <div><dt>RAM reservada</dt><dd class="num">{formatMB(node.reservedMb)}{node.totalMb ? ` de ${formatMB(node.totalMb)}` : ''}</dd></div>
    {#if node.cpus}<div><dt>CPUs</dt><dd class="num">{node.cpus}</dd></div>{/if}
    {#if node.agentVersion}<div><dt>Agente</dt><dd>{node.agentVersion}</dd></div>{/if}
  </dl>

  <footer>
    {#if node.isLocal}<span class="tag">Também roda o painel</span>{/if}
    {#if !confirming}
      <button class="btn btn-ghost btn-sm" type="button" onclick={() => { confirming = true; error = ''; typed = '' }}>
        {withBots ? 'Remover máquina e seus bots' : 'Remover'}
      </button>
    {/if}
  </footer>

  {#if confirming}
    <div class="confirm" role="group" aria-label="Confirmar remoção">
      {#if withBots}
        <p>
          Remover <strong>{node.name}</strong> e {node.botCount === 1 ? 'o bot dela' : `os ${node.botCount} bots dela`} do
          painel? A chave desta máquina deixa de valer e os bots, as variáveis e os zips somem daqui. Como a máquina
          está offline, nada é apagado nela: se a VPS voltar, os arquivos dos bots (e os bots que estavam ligados)
          podem continuar lá. Não dá para desfazer.
        </p>
        <label class="typed">
          Digite <strong class="exact">{node.name}</strong> para confirmar
          <input class="input" autocomplete="off" spellcheck="false" bind:value={typed} disabled={busy} />
        </label>
      {:else}
        <p>Remover <strong>{node.name}</strong>? A chave desta máquina deixa de valer e o agente não consegue mais se conectar.</p>
      {/if}
      {#if error}<p class="form-error" role="alert">{error}</p>{/if}
      <div class="buttons">
        <button class="btn btn-ghost btn-sm" type="button" onclick={() => (confirming = false)}>Cancelar</button>
        <button class="btn btn-danger btn-sm" type="button" disabled={busy || (withBots && typed !== node.name)} onclick={remove}>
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
    padding: 18px 20px;
    border: 1px solid var(--line);
    border-radius: var(--r-md);
    background: var(--surface);
    box-shadow: inset 0 3px 0 var(--ok);
  }
  .unit.offline {
    box-shadow: inset 0 3px 0 var(--off);
  }
  header {
    display: flex;
    align-items: center;
    gap: 12px;
  }
  .title {
    flex: 1;
    min-width: 0;
  }
  .title p {
    overflow: hidden;
    font-size: 0.85rem;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .meters {
    display: grid;
    gap: 12px;
  }
  .down {
    display: grid;
    gap: 4px;
    padding: 12px 14px;
    border: 1px dashed #563d78;
    border-radius: var(--r-sm);
    color: #e9d5ff;
    font-size: 0.9rem;
  }
  .down p {
    color: var(--muted);
  }
  .facts {
    display: flex;
    flex-wrap: wrap;
    gap: 10px 24px;
    margin: 0;
  }
  dt {
    font-size: 0.78rem;
    color: var(--muted);
  }
  dd {
    margin: 0;
    font-weight: 550;
  }
  footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding-top: 12px;
    border-top: 1px solid var(--line);
  }
  footer .btn {
    margin-left: auto;
  }
  .tag {
    font-size: 0.8rem;
    color: var(--accent);
  }
  .confirm {
    display: grid;
    gap: 10px;
    padding: 12px 14px;
    border: 1px solid #6b3036;
    border-radius: var(--r-sm);
    background: #22161b;
    font-size: 0.9rem;
  }
  .typed {
    display: grid;
    gap: 6px;
  }
  .exact {
    font-family: var(--mono);
    font-weight: 600;
    user-select: all;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
</style>
