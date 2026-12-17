<script>
  // Configurações → Backup do painel: the panel's own copy (database, the key that opens the
  // bots' variables, certificates), kept on a machine of another account. "Fazer agora" runs
  // one in the background (progress as panel.backup events); "Baixar agora" asks the panel
  // first (probe) so a refusal shows as a toast, then hands the browser a plain link; while a
  // backup runs it waits (both copy the database). The status is asked again every few
  // seconds while one runs, so a lost done/failed event can't leave the card stuck.
  import { onMount } from 'svelte'
  import { get } from 'svelte/store'
  import { api } from '../lib/api.js'
  import { nodeOnline, onPanelBackup, panelBackup } from '../lib/live.js'
  import { formatBytes, formatDate, since } from '../lib/format.js'
  import { jobText } from '../lib/backups.js'
  import {
    PANEL_BACKUP_KEEP,
    PANEL_BACKUP_POLL_MS,
    PANEL_BACKUP_URL,
    liveProgress,
    panelBackupView,
    panelDownloadUrl,
    panelProbeUrl,
  } from '../lib/panelbackup.js'
  import { toast } from '../lib/toast.js'

  let res = $state(null)
  let loadError = $state('')
  let starting = $state(false)
  let probing = $state(false)
  let now = $state(Date.now())
  // The live event the panel already said is over (see liveProgress).
  let staleLive = $state(null)

  async function load() {
    const before = get(panelBackup)
    try {
      res = await api('GET', PANEL_BACKUP_URL)
      loadError = ''
      if (!res.running) staleLive = before
    } catch (e) {
      if (e.status !== 401) loadError = e.message
    }
  }

  onMount(() => {
    load()
    const t = setInterval(() => (now = Date.now()), 30000)
    const off = onPanelBackup((j) => {
      if (j.phase === 'done') {
        toast.info('Backup do painel concluído.')
        load()
      } else if (j.phase === 'failed') {
        toast.error(`O backup do painel falhou: ${j.message || 'erro desconhecido.'}`)
        load()
      } else if (!res?.running) {
        load() // started by the daily schedule
      }
    })
    return () => {
      clearInterval(t)
      off()
    }
  })

  const view = $derived(panelBackupView(res, now))
  const live = $derived(liveProgress($panelBackup, staleLive))
  const running = $derived(!!live || view.running)

  // While a backup runs, ask the panel again now and then: the card leaves "Em andamento…"
  // even if the done/failed event never arrives.
  $effect(() => {
    if (!running) return
    const t = setInterval(load, PANEL_BACKUP_POLL_MS)
    return () => clearInterval(t)
  })
  // The holder's state now (live), else what the panel said when the page loaded.
  const holderOnline = $derived(view.copy ? ($nodeOnline[view.copy.nodeId] ?? view.copy.available) : false)

  async function backupNow() {
    starting = true
    try {
      await api('POST', PANEL_BACKUP_URL)
      toast.info('Backup do painel iniciado.')
      load()
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
    } finally {
      starting = false
    }
  }

  async function download() {
    if (running) return
    probing = true
    try {
      await api('GET', panelProbeUrl)
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
      return
    } finally {
      probing = false
    }
    const a = document.createElement('a')
    a.href = panelDownloadUrl
    a.download = ''
    document.body.appendChild(a)
    a.click()
    a.remove()
    toast.info('Gerando a cópia do painel; o download começa em instantes.')
  }

  const when = (s) => (s ? formatDate(s.at * 1000) : '')
</script>

<section class="panel card-pb" aria-labelledby="pb-title">
  <div class="head">
    <span class="icon" aria-hidden="true"><i class="bi bi-database-check"></i></span>
    <div>
      <h2 id="pb-title">Backup do painel</h2>
      <p class="muted">
        Todo dia, depois dos backups dos bots (04:00, horário do painel), o banco, a chave das variáveis e os certificados vão para
        uma máquina de outra conta. Ficam as {PANEL_BACKUP_KEEP} últimas cópias lá.
      </p>
    </div>
  </div>

  {#if loadError}
    <p class="form-error" role="alert">{loadError}</p>
    <div><button class="btn btn-sm" type="button" onclick={load}><i class="bi bi-arrow-clockwise" aria-hidden="true"></i>Tentar de novo</button></div>
  {:else if res === null}
    <div class="loading" role="status">
      <span class="sr-only">Carregando o backup do painel…</span>
      <span class="skeleton" style="height: 72px" aria-hidden="true"></span>
    </div>
  {:else}
    <dl class="facts">
      <div>
        <dt><i class="bi bi-clock" aria-hidden="true"></i>Última cópia</dt>
        <dd title={when(view.copy) || undefined}>
          {#if view.copy}
            {since(view.copy.at * 1000, now)}
            {#if view.stale}<span class="tag late"><i class="bi bi-hourglass-split" aria-hidden="true"></i>atrasada</span>{/if}
          {:else}
            <span class="muted">nenhuma ainda</span>
          {/if}
        </dd>
      </div>
      <div>
        <dt><i class="bi bi-hdd-network" aria-hidden="true"></i>Onde está</dt>
        <dd>
          {#if view.copy}
            <span class="where">
              <span class="dot {holderOnline ? 'ok' : 'off'}" aria-hidden="true"></span>
              <span class="name">{view.copy.nodeName || 'máquina removida'}</span>
              <span class="muted small">{holderOnline ? 'online' : 'offline'}</span>
            </span>
          {:else}
            <span class="muted">—</span>
          {/if}
        </dd>
      </div>
      <div>
        <dt><i class="bi bi-file-earmark-zip" aria-hidden="true"></i>Tamanho</dt>
        <dd class="num">{view.copy ? formatBytes(view.copy.size) : '—'}</dd>
      </div>
    </dl>

    {#if live}
      <div class="progress" role="status" aria-live="polite">
        <span class="spinner" aria-hidden="true"></span>
        <span class="muted num">{jobText(live) || 'Preparando…'}</span>
      </div>
    {:else if view.failure}
      <p class="form-error" role="alert">
        <span>
          <strong>A última tentativa falhou</strong> ({when(view.failure)}): {view.failure.error}
        </span>
      </p>
    {:else if view.state === 'none'}
      <p class="note-warn" role="note">
        <span>Ainda não há cópia do painel. Ela é feita depois dos backups dos bots, ou agora mesmo com “Fazer agora”.</span>
      </p>
    {/if}

    <div class="actions">
      <button class="btn btn-primary" type="button" disabled={starting || running} onclick={backupNow}>
        <i class="bi bi-cloud-arrow-up" class:spin={starting || running} aria-hidden="true"></i>{running ? 'Em andamento…' : starting ? 'Iniciando…' : 'Fazer agora'}
      </button>
      <button class="btn" type="button" disabled={probing || running} onclick={download}>
        <i class="bi {running ? 'bi-hourglass-split' : 'bi-download'}" aria-hidden="true"></i>{running
          ? 'Aguardando o backup em andamento…'
          : probing
            ? 'Preparando…'
            : 'Baixar agora'}
      </button>
    </div>

    <p class="secret muted">
      <i class="bi bi-key" aria-hidden="true"></i>
      <span>
        A cópia contém a chave que abre as variáveis dos bots: guarde o arquivo baixado em lugar seguro. Para recuperar o painel numa
        VPS nova, veja “Backup do painel e recuperação” em <span class="mono">docs/INSTALACAO.md</span>.
      </span>
    </p>
  {/if}
</section>

<style>
  .card-pb {
    display: grid;
    gap: 18px;
    padding: 24px;
  }
  .head {
    display: flex;
    align-items: flex-start;
    gap: 14px;
  }
  .icon {
    display: grid;
    place-items: center;
    flex: none;
    width: 40px;
    height: 40px;
    border: 1px solid var(--border-strong);
    border-radius: 11px;
    background: var(--raised);
    font-size: 1.1rem;
  }
  .head p.muted {
    margin-top: 4px;
    font-size: 0.875rem;
  }
  .facts {
    display: grid;
    gap: 10px;
    margin: 0;
    padding: 14px 16px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--raised);
  }
  .facts div {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    min-width: 0;
  }
  .facts dt {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    color: var(--muted);
    font-size: 0.84rem;
  }
  .facts dd {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    margin: 0;
    font-size: 0.9rem;
    font-weight: 550;
    text-align: right;
  }
  .where {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
  }
  .where .name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .small {
    font-size: 0.78rem;
    font-weight: 450;
  }
  .tag.late {
    border-color: rgb(245 158 11 / 0.4);
    color: var(--warn-ink);
  }
  .progress {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 12px;
    border: 1px solid rgb(59 130 246 / 0.3);
    border-radius: var(--r-sm);
    background: var(--busy-bg);
    font-size: 0.875rem;
    animation: rise var(--t) var(--ease);
  }
  .spinner {
    flex: none;
    width: 16px;
    height: 16px;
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
  .actions {
    display: flex;
    flex-wrap: wrap;
    gap: 10px;
  }
  .secret {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    font-size: 0.8125rem;
    line-height: 1.5;
  }
  .secret .bi {
    margin-top: 2px;
    color: var(--warn);
  }
  .loading {
    display: grid;
  }
</style>
