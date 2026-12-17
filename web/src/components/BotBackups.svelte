<script>
  // Backups tab: the copies of the bot kept on other machines (daily at 04:00, on demand, and
  // before a restore). Download streams the zip from the holder; restore opens RestoreDialog
  // (here or on another machine); delete asks first. Progress of a running backup or restore
  // arrives as bot.job events.
  import { onMount, untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { botJobs, nodeOnline, onBotJob, onNodeUpdated } from '../lib/live.js'
  import { formatBytes, formatDate, since } from '../lib/format.js'
  import { backupState, backupSummary, downloadUrl, groupByDay, jobLabel, jobText, kindIcon, kindLabel } from '../lib/backups.js'
  import { toast } from '../lib/toast.js'
  import Modal from './Modal.svelte'
  import NodeMark from './NodeMark.svelte'
  import RestoreDialog from './RestoreDialog.svelte'

  let { bot, offline = false } = $props()

  let backups = $state(null)
  let warning = $state('')
  let nodes = $state({}) // id → node, for the holder's icon, colour and account
  let loadError = $state('')
  let starting = $state(false)
  let now = $state(Date.now())

  let confirmOpen = $state(false)
  let target = $state(null)
  let deleting = $state(false)
  let deleteError = $state('')

  let restoreOpen = $state(false)
  let restoreFrom = $state(null)

  async function load() {
    try {
      const [res, ns] = await Promise.all([api('GET', `/api/bots/${bot.id}/backups`), api('GET', '/api/nodes')])
      backups = res.backups ?? []
      warning = res.warning ?? ''
      nodes = Object.fromEntries(ns.map((n) => [n.id, n]))
      loadError = ''
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(() => {
    load()
    const t = setInterval(() => (now = Date.now()), 30000)
    const offJob = onBotJob(bot.id, (j) => {
      if (j.job === 'restore' || j.job === 'move') {
        if (j.phase !== 'running') load() // the safety backup's row, holders that changed (toasts: BotDetail)
        return
      }
      if (j.job !== 'backup') return
      if (j.phase === 'done') {
        toast.info('Backup concluído.')
        load()
      } else if (j.phase === 'failed') {
        toast.error(`O backup falhou: ${j.message || 'erro desconhecido.'}`)
        load()
      } else if (!summary.running) {
        load() // started elsewhere (the daily schedule): show its row
      }
    })
    const offNodes = onNodeUpdated(() => load())
    return () => {
      clearInterval(t)
      offJob()
      offNodes()
    }
  })

  // A holder that comes online or drops changes what can be downloaded.
  let prevOnline = null
  $effect(() => {
    const on = $nodeOnline
    const list = untrack(() => backups)
    if (prevOnline && list?.some((b) => b.nodeId && (on[b.nodeId] ?? null) !== (prevOnline[b.nodeId] ?? null))) load()
    prevOnline = { ...on }
  })

  const summary = $derived(backupSummary(backups))
  const groups = $derived(groupByDay(backups, now))
  const job = $derived($botJobs[bot.id])
  const jobRunning = $derived(job?.phase === 'running' ? job : null) // any job: backup, restore, move, rollback
  const live = $derived(jobRunning && (jobRunning.job === 'backup' || jobRunning.job === 'restore') ? jobRunning : null)
  const running = $derived(!!jobRunning || !!summary.running)

  async function backupNow() {
    starting = true
    try {
      await api('POST', `/api/bots/${bot.id}/backups`)
      toast.info('Backup iniciado. Acompanhe o andamento aqui.')
      load()
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
    } finally {
      starting = false
    }
  }

  function askDelete(b) {
    target = b
    deleteError = ''
    confirmOpen = true
  }

  async function remove() {
    deleting = true
    deleteError = ''
    try {
      const res = await api('DELETE', `/api/bots/${bot.id}/backups/${target.id}`)
      confirmOpen = false
      toast.info(res?.pending ? 'A máquina que guarda o backup está offline; ele será apagado quando ela voltar.' : 'Backup apagado.')
      load()
    } catch (e) {
      if (e.status !== 401) deleteError = e.message
    } finally {
      deleting = false
    }
  }

  function askRestore(b) {
    restoreFrom = b
    restoreOpen = true
  }

  const holder = (b) => nodes[b.nodeId] ?? null
  const time = (b) => new Date(b.createdAt * 1000).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })
</script>

<div class="backups">
  <section class="panel block intro">
    <div class="intro-text">
      <h2><i class="bi bi-shield-check" aria-hidden="true"></i>Backups</h2>
      <p class="muted">
        Todo dia às 04:00 (horário do painel) o painel copia o código e os dados do bot para outra máquina, de preferência de outra
        conta. Ficam os 7 últimos automáticos, 5 manuais e 1 de segurança (feito antes de restaurar).
      </p>
    </div>
    <button
      class="btn btn-primary"
      type="button"
      disabled={starting || running || offline}
      title={offline ? 'A máquina do bot está offline' : undefined}
      onclick={backupNow}
    >
      <i class="bi bi-cloud-arrow-up" class:spin={starting} aria-hidden="true"></i>{starting ? 'Iniciando…' : 'Fazer backup agora'}
    </button>

    {#if backups}
      <dl class="stats">
        <div>
          <dt><i class="bi bi-archive" aria-hidden="true"></i>Cópias</dt>
          <dd class="num">{summary.count}{#if summary.count && summary.available !== summary.count}<span class="muted"> · {summary.available} disponíveis</span>{/if}</dd>
        </div>
        <div>
          <dt><i class="bi bi-clock" aria-hidden="true"></i>Último backup</dt>
          <dd title={summary.latest ? formatDate(summary.latest.createdAt * 1000) : undefined}>
            {summary.latest ? since(summary.latest.createdAt * 1000, now) : 'nenhum ainda'}
          </dd>
        </div>
        <div>
          <dt><i class="bi bi-hdd" aria-hidden="true"></i>Espaço usado</dt>
          <dd class="num">{summary.count ? formatBytes(summary.size) : '—'}</dd>
        </div>
      </dl>
    {/if}
  </section>

  {#if live}
    <div class="progress panel" role="status" aria-live="polite">
      <span class="spinner" aria-hidden="true"></span>
      <div class="p-text">
        <strong>{live.job === 'restore' ? 'Restauração em andamento' : 'Backup em andamento'}</strong>
        <span class="muted num">{jobText(live) || 'Preparando…'}</span>
      </div>
      <span class="bar" aria-hidden="true"><span></span></span>
    </div>
  {/if}

  {#if warning}
    <p class="note-warn" role="alert">
      <span>
        <strong>{warning}.</strong>
        {#if warning.startsWith('Nenhuma')}
          Se a conta desta máquina for perdida, as cópias vão junto. Informe a conta de cada máquina em
          <a href="#/machines">Máquinas</a> e mantenha uma máquina de outra conta online.
        {:else}
          As cópias mais recentes não podem ser baixadas nem restauradas até ela voltar.
        {/if}
      </span>
    </p>
  {/if}

  {#if offline && summary.available > 0 && !running}
    <div class="recover panel" role="note">
      <span class="r-icon" aria-hidden="true"><i class="bi bi-life-preserver"></i></span>
      <p>
        <strong>A máquina do bot está offline.</strong>
        <span class="muted">Para colocá-lo de volta no ar, use <em>Restaurar</em> num backup disponível e escolha outra máquina. Quando a antiga voltar, a cópia de lá é apagada sozinha.</span>
      </p>
    </div>
  {/if}

  {#if loadError}
    <p class="form-error" role="alert">{loadError}</p>
    <div><button class="btn" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
  {:else if backups === null}
    <div class="loading" role="status">
      <span class="sr-only">Carregando backups…</span>
      {#each { length: 3 } as _, i (i)}<span class="skeleton" style="height: 64px" aria-hidden="true"></span>{/each}
    </div>
  {:else if backups.length === 0}
    <div class="empty">
      <span class="icon" aria-hidden="true"><i class="bi bi-shield-check"></i></span>
      <h2>Nenhum backup ainda</h2>
      <p>O primeiro backup automático é feito na próxima madrugada, às 04:00 (horário do painel). Para ter uma cópia já, use “Fazer backup agora”.</p>
    </div>
  {:else}
    {#each groups as g (g.key)}
      <section class="day" aria-label={g.label}>
        <h3 class="day-label">{g.label}</h3>
        <ul class="list">
          {#each g.items as b (b.id)}
            {@const st = backupState(b)}
            {@const h = holder(b)}
            <li class="item {st.tone}">
              <span class="kind" aria-hidden="true"><i class="bi {kindIcon(b.kind)}"></i></span>
              <div class="main">
                <p class="line1">
                  <strong class="num">{time(b)}</strong>
                  <span class="tag">{kindLabel(b.kind)}</span>
                  <span class="badge {st.tone}"><i class="bi {st.icon}" class:spin={b.status === 'running'} aria-hidden="true"></i>{st.label}</span>
                </p>
                <p class="line2 muted">
                  {#if b.status === 'ok'}<span class="num">{formatBytes(b.size)}</span><span class="sep" aria-hidden="true">·</span>{/if}
                  <span class="holder">
                    {#if h}<NodeMark node={h} size="xs" />{/if}
                    <span>{b.nodeName || h?.name || 'Nenhuma máquina'}</span>
                    {#if h?.account}<span class="acc"><i class="bi bi-person-badge" aria-hidden="true"></i>{h.account}</span>{/if}
                    {#if b.status === 'ok' && b.sameAccount}
                      <span class="same" title="Guardado na mesma conta (ou na mesma máquina) do bot"><i class="bi bi-exclamation-triangle" aria-hidden="true"></i>mesma conta</span>
                    {/if}
                  </span>
                </p>
                {#if b.status === 'failed' && b.error}
                  <p class="err">{b.error}</p>
                {:else if b.status === 'deleting'}
                  <p class="muted note">Será apagado quando a máquina que o guarda voltar.</p>
                {/if}
              </div>
              <div class="actions">
                {#if b.status === 'ok'}
                  <button
                    class="btn btn-sm"
                    type="button"
                    disabled={!b.available || running}
                    title={!b.available ? 'A máquina que guarda este backup está offline' : running ? `${jobLabel(jobRunning?.job ?? 'backup')} em andamento` : undefined}
                    onclick={() => askRestore(b)}
                  >
                    <i class="bi bi-arrow-counterclockwise" aria-hidden="true"></i>Restaurar
                  </button>
                  {#if b.available}
                    <a class="btn btn-sm" href={downloadUrl(bot.id, b.id)} download>
                      <i class="bi bi-download" aria-hidden="true"></i>Baixar
                    </a>
                  {:else}
                    <button class="btn btn-sm" type="button" disabled title="A máquina que guarda este backup está offline">
                      <i class="bi bi-download" aria-hidden="true"></i>Baixar
                    </button>
                  {/if}
                {/if}
                {#if b.status === 'ok' || b.status === 'failed'}
                  <button class="btn btn-ghost btn-sm btn-icon" type="button" aria-label="Apagar backup de {formatDate(b.createdAt * 1000)}" title="Apagar" disabled={running} onclick={() => askDelete(b)}>
                    <i class="bi bi-trash3" aria-hidden="true"></i>
                  </button>
                {/if}
              </div>
            </li>
          {/each}
        </ul>
      </section>
    {/each}
  {/if}
</div>

<RestoreDialog bind:open={restoreOpen} {bot} backup={restoreFrom} />

<Modal bind:open={confirmOpen} title="Apagar backup" icon="bi-trash3" locked={deleting}>
  {#if target}
    <div class="confirm">
      <p>
        Apagar o backup <strong>{kindLabel(target.kind).toLowerCase()}</strong> de
        <strong>{formatDate(target.createdAt * 1000)}</strong>{target.status === 'ok' ? ` (${formatBytes(target.size)})` : ''}?
        {#if target.status === 'ok'}A cópia some da máquina {target.nodeName || ''} e não dá para desfazer.{/if}
      </p>
      {#if deleteError}<p class="form-error" role="alert">{deleteError}</p>{/if}
      <div class="buttons">
        <button class="btn btn-ghost" type="button" disabled={deleting} onclick={() => (confirmOpen = false)}>Cancelar</button>
        <button class="btn btn-danger" type="button" disabled={deleting} onclick={remove}>
          <i class="bi bi-trash3" aria-hidden="true"></i>{deleting ? 'Apagando…' : 'Apagar backup'}
        </button>
      </div>
    </div>
  {/if}
</Modal>

<style>
  .backups {
    display: grid;
    gap: 16px;
  }
  .block {
    padding: 22px;
  }
  .intro {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: start;
    gap: 16px 24px;
    background:
      radial-gradient(120% 140% at 100% 0%, rgb(255 255 255 / 0.035), transparent 55%),
      var(--surface);
  }
  .intro-text {
    display: grid;
    gap: 4px;
  }
  .intro h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .intro h2 .bi {
    color: var(--ok);
  }
  .intro p {
    max-width: 68ch;
    font-size: 0.875rem;
  }
  .stats {
    grid-column: 1 / -1;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 12px;
    margin: 0;
    padding-top: 16px;
    border-top: 1px solid var(--border);
  }
  .stats div {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .stats dt {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    color: var(--muted);
    font-size: 0.78rem;
  }
  .stats dd {
    margin: 0;
    font-size: 0.98rem;
    font-weight: 600;
    letter-spacing: -0.01em;
  }
  .stats dd .muted {
    font-size: 0.8rem;
    font-weight: 450;
  }
  .progress {
    position: relative;
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 14px 18px;
    overflow: hidden;
    border-color: rgb(59 130 246 / 0.3);
    background: linear-gradient(90deg, var(--busy-bg), transparent 70%), var(--surface);
    animation: rise var(--t) var(--ease);
  }
  .p-text {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .p-text .muted {
    font-size: 0.84rem;
  }
  .bar {
    position: absolute;
    right: 0;
    bottom: 0;
    left: 0;
    height: 2px;
    overflow: hidden;
    background: rgb(59 130 246 / 0.15);
  }
  .bar span {
    position: absolute;
    inset: 0 auto 0 0;
    width: 35%;
    background: var(--busy);
    animation: slide 1.4s var(--ease) infinite;
  }
  @keyframes slide {
    from {
      transform: translateX(-100%);
    }
    to {
      transform: translateX(300%);
    }
  }
  .spinner {
    flex: none;
    width: 18px;
    height: 18px;
    border: 2px solid rgb(96 165 250 / 0.3);
    border-top-color: var(--busy-ink);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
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
  .recover {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 14px 18px;
    border-color: rgb(245 158 11 / 0.3);
    background: linear-gradient(90deg, var(--warn-bg), transparent 70%), var(--surface);
    animation: rise var(--t) var(--ease);
  }
  .recover p {
    display: grid;
    gap: 2px;
    font-size: 0.875rem;
  }
  .recover em {
    color: var(--text);
    font-style: normal;
    font-weight: 600;
  }
  .r-icon {
    display: grid;
    place-items: center;
    flex: none;
    width: 34px;
    height: 34px;
    border: 1px solid rgb(245 158 11 / 0.35);
    border-radius: 10px;
    color: var(--warn);
    font-size: 1rem;
  }
  .note-warn a {
    color: inherit;
    text-underline-offset: 3px;
  }
  .loading {
    display: grid;
    gap: 8px;
  }
  .day {
    display: grid;
    gap: 8px;
    animation: rise var(--t) var(--ease);
  }
  .day-label {
    padding-left: 2px;
    color: var(--muted);
    font-size: 0.75rem;
    font-weight: 600;
    letter-spacing: 0.06em;
    text-transform: uppercase;
  }
  .list {
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .item {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 12px 14px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--surface);
    transition:
      border-color var(--t-fast),
      background var(--t-fast);
  }
  .item:hover {
    border-color: var(--border-strong);
  }
  .item.bad {
    border-color: rgb(239 68 68 / 0.22);
  }
  .item.busy {
    border-color: rgb(59 130 246 / 0.28);
  }
  .item:is(.idle, .off) {
    opacity: 0.85;
  }
  .kind {
    display: grid;
    place-items: center;
    width: 36px;
    height: 36px;
    flex: none;
    border: 1px solid var(--border-strong);
    border-radius: var(--r-sm);
    background: var(--raised);
    color: var(--muted);
    font-size: 1.05rem;
  }
  .item.ok .kind {
    color: var(--ok);
  }
  .main {
    display: grid;
    gap: 4px;
    flex: 1;
    min-width: 0;
  }
  .line1,
  .line2 {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px 10px;
  }
  .line2 {
    font-size: 0.82rem;
  }
  .sep {
    color: var(--faint);
  }
  .holder {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px 8px;
    min-width: 0;
  }
  .acc {
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }
  .same {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    color: var(--warn-ink);
  }
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 2px 9px;
    border: 1px solid transparent;
    border-radius: var(--r-pill);
    font-size: 0.75rem;
    font-weight: 600;
    white-space: nowrap;
  }
  .badge.ok {
    border-color: rgb(34 197 94 / 0.2);
    background: var(--ok-bg);
    color: var(--ok-ink);
  }
  .badge.busy {
    border-color: rgb(59 130 246 / 0.22);
    background: var(--busy-bg);
    color: var(--busy-ink);
  }
  .badge.bad {
    border-color: rgb(239 68 68 / 0.22);
    background: var(--bad-bg);
    color: var(--bad-ink);
  }
  .badge:is(.idle, .off) {
    border-color: rgb(115 115 115 / 0.22);
    background: var(--idle-bg);
    color: var(--idle-ink);
  }
  .err {
    color: var(--bad-ink);
    font-size: 0.82rem;
    overflow-wrap: anywhere;
  }
  .note {
    font-size: 0.8rem;
  }
  .actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: none;
  }
  .confirm {
    display: grid;
    gap: 16px;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
  @media (max-width: 640px) {
    .intro {
      grid-template-columns: minmax(0, 1fr);
    }
    .stats {
      grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    }
    .item {
      flex-wrap: wrap;
    }
    .actions {
      width: 100%;
      justify-content: flex-end;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .bar span,
    .spinner,
    .spin {
      animation: none;
    }
  }
</style>
