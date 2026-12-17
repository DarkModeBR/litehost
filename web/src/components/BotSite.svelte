<script>
  // Configurações → Site do bot: publish the bot's own web server at https://<slug>.<domínio>.
  // PUT /api/bots/{id}/site answers {site, restartNeeded}: when the PORT the bot gets changed
  // and it is running, the toast offers "Reiniciar bot".
  import { untrack } from 'svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.js'
  import { DEFAULT_PORT, PORT_HINT, normalizeSlug, portHint, siteAddress, siteError, slugError, portError } from '../lib/sites.js'

  // locked: a restore or move is running (the panel answers 409 meanwhile).
  let { bot, locked = false, offline = false, onchange } = $props()

  const uid = $props.id()
  // The form is seeded once; the parent remounts it ({#key}) when the bot changes elsewhere.
  const seed = untrack(() => bot.site ?? {})
  let saved = $state({ enabled: !!seed.enabled, slug: seed.slug ?? '', port: seed.port || DEFAULT_PORT })
  let site = $state(untrack(() => ({ ...saved })))
  let view = $state(untrack(() => bot.site ?? null)) // prefix / suffix / url as the panel gave them
  let saving = $state(false)
  let error = $state('')
  let touchedSlug = $state(false)
  let touchedPort = $state(false)

  const dirty = $derived(
    site.enabled !== saved.enabled || normalizeSlug(site.slug) !== saved.slug || Number(site.port) !== Number(saved.port),
  )
  const problem = $derived(siteError(site))
  const slugProblem = $derived(touchedSlug && (site.enabled || normalizeSlug(site.slug)) ? slugError(site.slug) : '')
  const portProblem = $derived(touchedPort && site.enabled ? portError(site.port) : '')
  const preview = $derived(siteAddress(view, site.slug))
  const liveURL = $derived(saved.enabled && view?.url ? view.url : '')

  async function restart() {
    try {
      await api('POST', `/api/bots/${encodeURIComponent(bot.id)}/restart`)
      toast.info('Reiniciando o bot…')
    } catch (e) {
      if (e.status !== 401) toast.error(e.message)
    }
  }

  async function save(e) {
    e.preventDefault()
    touchedSlug = touchedPort = true
    error = ''
    if (problem) {
      error = problem
      return
    }
    saving = true
    try {
      const body = { enabled: site.enabled, slug: normalizeSlug(site.slug), port: Number(site.port) || 0 }
      const out = await api('PUT', `/api/bots/${encodeURIComponent(bot.id)}/site`, body)
      view = out.site
      saved = { enabled: out.site.enabled, slug: out.site.slug, port: out.site.port || DEFAULT_PORT }
      site = { ...saved }
      onchange?.({ ...bot, site: out.site })
      const msg = out.site.enabled ? 'Site do bot salvo.' : 'Site do bot desligado.'
      if (out.restartNeeded) toast.action(`${msg} Reinicie o bot para ele usar a nova porta.`, { label: 'Reiniciar bot', icon: 'bi-arrow-clockwise', run: restart })
      else toast.info(msg)
    } catch (err) {
      if (err.status !== 401) error = err.message
    } finally {
      saving = false
    }
  }

  function toggle() {
    site.enabled = !site.enabled
    if (site.enabled && !site.port) site.port = DEFAULT_PORT
  }
</script>

<form class="panel block" onsubmit={save} novalidate aria-labelledby="{uid}-title">
  <div class="top">
    <div class="title">
      <h2 id="{uid}-title"><i class="bi bi-globe2" aria-hidden="true"></i>Site do bot</h2>
      <p class="muted">
        Publica o servidor web do bot (um painel, uma página de status, webhooks) num endereço próprio, com HTTPS.
      </p>
    </div>
    <button
      type="button"
      class="switch"
      role="switch"
      aria-checked={site.enabled}
      aria-label="Publicar o site do bot"
      disabled={saving || locked}
      onclick={toggle}
    >
      <span class="knob" aria-hidden="true"></span>
    </button>
  </div>

  {#if liveURL}
    <div class="live">
      <span class="dot" aria-hidden="true"></span>
      <a class="url" href={liveURL} target="_blank" rel="noopener noreferrer">{liveURL}</a>
      <a class="btn btn-sm" href={liveURL} target="_blank" rel="noopener noreferrer">
        <i class="bi bi-box-arrow-up-right" aria-hidden="true"></i>Abrir site
      </a>
    </div>
  {/if}

  <div class="two" class:off={!site.enabled}>
    <div class="field">
      <label for="{uid}-slug">Endereço</label>
      <input
        id="{uid}-slug"
        class="input mono"
        spellcheck="false"
        autocomplete="off"
        autocapitalize="off"
        maxlength="40"
        placeholder="meu-bot"
        bind:value={site.slug}
        onblur={() => (touchedSlug = true)}
        aria-invalid={!!slugProblem}
        aria-describedby="{uid}-slug-hint"
        disabled={saving || locked}
      />
      <p class="hint preview" id="{uid}-slug-hint">
        {#if slugProblem}<span class="bad">{slugProblem}</span>{:else}<span class="mono">{preview}</span>{/if}
      </p>
    </div>
    <div class="field">
      <label for="{uid}-port">Porta</label>
      <input
        id="{uid}-port"
        class="input num mono"
        type="number"
        min="1024"
        max="65535"
        step="1"
        bind:value={site.port}
        onblur={() => (touchedPort = true)}
        aria-invalid={!!portProblem}
        aria-describedby="{uid}-port-hint"
        disabled={saving || locked}
      />
      <p class="hint" id="{uid}-port-hint">
        {#if portProblem}<span class="bad">{portProblem}</span>{:else}A porta em que o bot escuta, única nesta máquina.{/if}
      </p>
    </div>
  </div>

  <div class="howto">
    <p><i class="bi bi-info-circle" aria-hidden="true"></i>{PORT_HINT}</p>
    <code>{portHint(bot.language)}</code>
    <p class="hint">
      Com o site ligado, o painel define PORT={Number(site.port) || DEFAULT_PORT} para o bot; um PORT em Variáveis é
      substituído enquanto o site estiver ligado.
    </p>
  </div>

  {#if offline && dirty}<p class="hint">A máquina do bot está offline; ligar, desligar ou trocar a porta só funciona com ela online.</p>{/if}
  {#if locked}<p class="hint">Disponível quando a restauração ou a mudança de máquina terminar.</p>{/if}
  {#if error}<p class="form-error" role="alert">{error}</p>{/if}
  <div>
    <button class="btn btn-primary" type="submit" disabled={saving || !dirty || locked}>
      <i class="bi bi-check2" aria-hidden="true"></i>{saving ? 'Salvando…' : 'Salvar site'}
    </button>
  </div>
</form>

<style>
  .block {
    display: grid;
    gap: 14px;
    padding: 22px;
  }
  .top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 16px;
  }
  .title {
    display: grid;
    gap: 6px;
  }
  .title h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 1.02rem;
  }
  .title h2 .bi {
    color: var(--muted);
  }
  .switch {
    position: relative;
    flex: none;
    width: 42px;
    height: 24px;
    margin-top: 2px;
    padding: 0;
    border: 1px solid var(--border-strong);
    border-radius: 999px;
    background: var(--raised);
    cursor: pointer;
    transition:
      background var(--t-fast),
      border-color var(--t-fast);
  }
  .switch .knob {
    position: absolute;
    top: 3px;
    left: 3px;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    background: var(--muted);
    transition:
      transform var(--t) var(--ease),
      background var(--t-fast);
  }
  .switch[aria-checked='true'] {
    border-color: var(--text);
    background: var(--text);
  }
  .switch[aria-checked='true'] .knob {
    transform: translateX(18px);
    background: var(--primary-ink);
  }
  .switch:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }
  .live {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
    padding: 10px 12px;
    border: 1px solid rgb(34 197 94 / 0.3);
    border-radius: var(--r-sm);
    background: var(--ok-bg);
    animation: rise var(--t) var(--ease);
  }
  .live .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--ok);
    box-shadow: 0 0 0 3px rgb(34 197 94 / 0.18);
  }
  .live .url {
    flex: 1 1 auto;
    min-width: 0;
    overflow: hidden;
    color: var(--text);
    font-family: var(--mono);
    font-size: 0.84rem;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .two {
    display: grid;
    grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr);
    gap: 14px;
    transition: opacity var(--t-fast);
  }
  .two.off {
    opacity: 0.7;
  }
  .preview .mono {
    font-family: var(--mono);
    font-size: 0.78rem;
    word-break: break-all;
  }
  .bad {
    color: var(--bad-ink);
  }
  .howto {
    display: grid;
    gap: 8px;
    padding: 12px 14px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
  }
  .howto p:first-child {
    display: flex;
    align-items: baseline;
    gap: 8px;
    font-size: 0.875rem;
  }
  .howto p:first-child .bi {
    color: var(--muted);
  }
  .howto code {
    display: block;
    overflow-x: auto;
    padding: 8px 10px;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--console);
    color: var(--console-text);
    font-family: var(--mono);
    font-size: 0.8rem;
    white-space: pre;
  }
  @media (max-width: 640px) {
    .two {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
