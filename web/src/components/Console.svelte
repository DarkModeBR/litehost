<script>
  // Live console for one bot. Lines are plain text (ANSI stripped, never HTML), capped at 500.
  // While installing / install_failed it first loads GET …/install-log. After the agent or
  // the browser reconnects, the agent re-sends its log tail with fresh timestamps, so lines
  // arriving after a (re)subscribe are held briefly and any replayed overlap with what is
  // already on screen is dropped (replayOverlap, text-based).
  import { onMount, tick } from 'svelte'
  import { api } from '../lib/api.js'
  import { subscribeLogs, connected, nodeOnline } from '../lib/live.js'
  import { createLineBuffer, stripAnsi, replayOverlap } from '../lib/console.js'

  let { botId, nodeId, status } = $props()

  const MAX = 500
  const SETTLE_MS = 300 // quiet time that ends a replay burst
  const BURST_MAX_MS = 2000 // never hold lines longer than this
  const RESYNC_IDLE_MS = 5000 // no replay arrived: stop holding lines

  const history = createLineBuffer(MAX) // what we have received (dedupe reference)
  const view = createLineBuffer(MAX) // what is on screen ("Limpar tela" clears only this)
  let lines = $state([])
  let loadNote = $state('')
  let follow = $state(true)
  let well

  let seq = 0
  let resync = false
  let ready = false // install log loaded (or not needed)
  let pending = []
  let settleTimer = null
  let burstTimer = null
  let idleTimer = null
  let frame = 0

  const keyOf = (l) => l.source + '\0' + l.raw
  const timeFmt = new Intl.DateTimeFormat('pt-BR', { hour: '2-digit', minute: '2-digit', second: '2-digit' })

  function toLine(l) {
    const raw = typeof l?.line === 'string' ? l.line : ''
    const text = stripAnsi(raw).replace(/\r/g, '')
    const source = l?.source === 'install' ? 'install' : 'bot'
    // LogLine carries no stdout/stderr flag (journalctl -o cat merges them); a future
    // `stream: "stderr"` is honoured, and the agent's own "Erro: …" install lines are marked.
    const err = l?.stream === 'stderr' || (source === 'install' && text.startsWith('Erro:'))
    const t = Number(l?.time)
    return { id: ++seq, raw, text, source, err, time: t > 0 ? timeFmt.format(new Date(t)) : '' }
  }

  function render() {
    if (frame) return
    frame = requestAnimationFrame(async () => {
      frame = 0
      lines = view.lines()
      await tick()
      if (follow && well) well.scrollTop = well.scrollHeight
    })
  }

  function append(list) {
    for (const l of list) {
      history.push(l)
      view.push(l)
    }
    if (list.length) render()
  }

  function clearTimers() {
    clearTimeout(settleTimer)
    clearTimeout(burstTimer)
    clearTimeout(idleTimer)
    settleTimer = burstTimer = idleTimer = null
  }

  function settle() {
    if (!ready) return // wait for the install log; lines stay pending
    clearTimers()
    const m = replayOverlap(history.lines(), pending, keyOf)
    const fresh = pending.slice(m)
    pending = []
    resync = false
    append(fresh)
  }

  // The next lines may be a replay of the tail we already have.
  function startResync() {
    if (resync) return
    resync = true
    clearTimers()
    idleTimer = setTimeout(() => {
      if (!pending.length) {
        resync = false
        idleTimer = null
      }
    }, RESYNC_IDLE_MS)
  }

  function onLine(l) {
    const line = toLine(l)
    if (!resync) return append([line])
    pending.push(line)
    clearTimeout(idleTimer)
    clearTimeout(settleTimer)
    settleTimer = setTimeout(settle, SETTLE_MS)
    if (!burstTimer) burstTimer = setTimeout(settle, BURST_MAX_MS)
    if (pending.length >= MAX) settle()
  }

  async function loadInstallLog() {
    try {
      const res = await api('GET', `/api/bots/${botId}/install-log`)
      const got = (res?.lines ?? []).map(toLine)
      append(got)
    } catch (e) {
      if (e.status !== 401) loadNote = `Não foi possível carregar o log da instalação: ${e.message}`
    }
    ready = true
    if (pending.length) settle()
  }

  onMount(() => {
    startResync()
    const unsub = subscribeLogs(botId, onLine)
    if (status === 'installing' || status === 'install_failed') loadInstallLog()
    else ready = true

    // Re-subscribes after a browser reconnect or an agent reconnect replay the tail.
    let wasConnected = true
    let wasOnline = true
    const offConn = connected.subscribe((c) => {
      if (c && !wasConnected) startResync()
      wasConnected = c
    })
    const offNode = nodeOnline.subscribe((m) => {
      const on = m[nodeId]
      if (on === true && !wasOnline) startResync()
      if (on !== undefined) wasOnline = on
    })
    return () => {
      unsub()
      offConn()
      offNode()
      clearTimers()
      cancelAnimationFrame(frame)
    }
  })

  function onScroll() {
    if (!well) return
    follow = well.scrollHeight - well.scrollTop - well.clientHeight < 24
  }

  function toEnd() {
    follow = true
    if (well) well.scrollTop = well.scrollHeight
  }

  function clearScreen() {
    view.clear()
    lines = []
    follow = true
  }
</script>

<div class="console">
  <div class="bar">
    <p class="muted small status-line">
      <i class="bi {status === 'installing' ? 'bi-hourglass-split' : status === 'install_failed' ? 'bi-exclamation-octagon' : 'bi-broadcast'}" aria-hidden="true"></i>
      {#if status === 'installing'}
        Instalando dependências. A saída aparece aqui ao vivo.
      {:else if status === 'install_failed'}
        A instalação falhou. Veja o log abaixo, corrija o projeto e envie um novo zip.
      {:else}
        Últimas {MAX} linhas e saída ao vivo.
      {/if}
    </p>
    <button class="btn btn-sm btn-ghost" type="button" onclick={clearScreen} disabled={!lines.length}>
      <i class="bi bi-eraser" aria-hidden="true"></i>Limpar tela
    </button>
  </div>

  {#if loadNote}
    <p class="form-error">{loadNote}</p>
  {/if}

  <div class="frame">
    <div class="chrome" aria-hidden="true">
      <span></span><span></span><span></span>
      <p>console</p>
    </div>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (a scrollable log must be reachable by keyboard) -->
    <div
      class="well"
      bind:this={well}
      onscroll={onScroll}
      role="log"
      aria-live="off"
      aria-label="Console do bot"
      tabindex="0"
    >
      {#if lines.length === 0}
        <p class="empty-line"><span class="caret"></span>Nenhuma linha ainda. Quando o bot escrever algo, aparece aqui.</p>
      {:else}
        {#each lines as l (l.id)}
          <div class="line {l.source}" class:err={l.err}>
            <span class="t" aria-hidden="true">{l.time}</span>
            <span class="txt">{l.text}</span>
          </div>
        {/each}
      {/if}
    </div>
    {#if !follow && lines.length}
      <button class="btn btn-sm to-end" type="button" onclick={toEnd}>
        <i class="bi bi-arrow-down" aria-hidden="true"></i>Voltar ao fim
      </button>
    {/if}
  </div>
  <p class="legend small muted">
    <span class="key install"></span> instalação
    <span class="key err"></span> erro
  </p>
</div>

<style>
  .console {
    display: grid;
    gap: 10px;
  }
  .bar {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 12px;
  }
  .small {
    font-size: 0.85rem;
  }
  .status-line {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }
  .frame {
    position: relative;
    overflow: hidden;
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background: var(--console);
  }
  /* A terminal title bar: three neutral dots and a label. */
  .chrome {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 9px 14px;
    border-bottom: 1px solid var(--border);
    background: var(--bg);
  }
  .chrome span {
    width: 9px;
    height: 9px;
    border-radius: 50%;
    background: var(--border-strong);
  }
  .chrome p {
    margin-left: 8px;
    color: var(--muted);
    font-family: var(--mono);
    font-size: 0.72rem;
  }
  .well {
    height: min(60vh, 560px);
    min-height: 260px;
    overflow: auto;
    padding: 10px 0;
    font-family: var(--mono);
    font-size: 0.8rem;
    line-height: 1.6;
    scrollbar-color: var(--border-strong) transparent;
  }
  .well:focus-visible {
    outline-offset: -2px;
  }
  .line {
    display: grid;
    grid-template-columns: 74px minmax(0, 1fr);
    gap: 10px;
    padding: 0 14px 0 11px;
    border-left: 3px solid transparent;
  }
  .line:hover {
    background: rgb(255 255 255 / 0.03);
  }
  .line.install {
    border-left-color: rgb(59 130 246 / 0.55);
  }
  .line.err {
    border-left-color: var(--bad);
    background: rgb(239 68 68 / 0.07);
  }
  .line.err .txt {
    color: var(--bad-text);
  }
  .t {
    color: var(--muted);
    opacity: 0.75;
    font-variant-numeric: tabular-nums;
    user-select: none;
  }
  .txt {
    color: var(--console-text);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .empty-line {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 4px 14px;
    color: var(--muted);
  }
  .caret {
    width: 7px;
    height: 14px;
    background: var(--muted);
    animation: blink 1.1s steps(1) infinite;
  }
  .to-end {
    position: absolute;
    right: 16px;
    bottom: 14px;
    background: var(--raised);
    box-shadow: 0 6px 18px rgb(0 0 0 / 0.5);
    animation: rise var(--t) var(--ease);
  }
  .legend {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .key {
    display: inline-block;
    width: 3px;
    height: 12px;
    margin-left: 8px;
    background: rgb(59 130 246 / 0.55);
  }
  .key:first-child {
    margin-left: 0;
  }
  .key.err {
    background: var(--bad);
  }
  @media (max-width: 560px) {
    .line {
      grid-template-columns: minmax(0, 1fr);
      gap: 0;
    }
    .t {
      display: none;
    }
  }
</style>
