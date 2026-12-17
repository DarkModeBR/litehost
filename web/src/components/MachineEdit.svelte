<script>
  // Editar máquina: name, description, account, icon and colour → PATCH /api/nodes/{id} (every field).
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.js'
  import {
    NODE_COLORS,
    NODE_NAME_MAX,
    NODE_DESC_MAX,
    NODE_ACCOUNT_MAX,
    checkNodeMeta,
    iconLabel,
    iconOptions,
    nodeIcon,
    nodeColor,
  } from '../lib/nodes.js'
  import Modal from './Modal.svelte'
  import NodeMark from './NodeMark.svelte'

  // accounts: the accounts already used on other machines, offered as suggestions.
  let { open = $bindable(false), node = null, accounts = [], onsaved } = $props()

  const uid = $props.id()
  let name = $state('')
  let description = $state('')
  let icon = $state('')
  let color = $state('')
  let account = $state('')
  let error = $state('')
  let busy = $state(false)

  // Seed the form each time it opens.
  $effect(() => {
    if (open && node) {
      name = node.name ?? ''
      description = node.description ?? ''
      icon = nodeIcon(node)
      color = nodeColor(node)
      account = node.account ?? ''
      error = ''
      busy = false
    }
  })

  // An icon set elsewhere (any bi-* the API accepts) stays selectable while trying others.
  const icons = $derived(iconOptions(node?.icon))
  const custom = $derived(!NODE_COLORS.some((c) => c.value === color))
  const descLen = $derived([...description].length)

  async function save(e) {
    e.preventDefault()
    const { body, error: msg } = checkNodeMeta({ name, description, icon, color, account })
    error = msg
    if (msg) return
    busy = true
    try {
      const updated = await api('PATCH', `/api/nodes/${node.id}`, body)
      onsaved?.(updated)
      toast.info(`Máquina ${updated.name} atualizada.`)
      open = false
    } catch (err) {
      if (err.status !== 401) error = err.message
    } finally {
      busy = false
    }
  }
</script>

<Modal bind:open title="Editar máquina" icon="bi-pencil" locked={busy} wide>
  {#if node}
    <form class="form" onsubmit={save} novalidate>
      <!-- Live preview of the card header. -->
      <div class="preview" aria-hidden="true">
        <NodeMark {icon} {color} size="lg" />
        <div class="pv-text">
          <strong>{name.trim() || 'Sem nome'}</strong>
          <span>{description.trim() || node.hostname || 'Sem descrição'}</span>
        </div>
        <div class="pv-side">
          {#if account.trim()}<span class="tag pv-acc"><i class="bi bi-person-badge" aria-hidden="true"></i>{account.trim()}</span>{/if}
          {#if node.ip}<span class="pv-ip mono">{node.ip}</span>{/if}
        </div>
      </div>

      <fieldset class="grid2" disabled={busy}>
        <div class="field">
          <label for="{uid}-name">Nome</label>
          <input
            id="{uid}-name"
            class="input"
            maxlength={NODE_NAME_MAX}
            autocomplete="off"
            bind:value={name}
            aria-invalid={error && !name.trim() ? 'true' : undefined}
          />
        </div>
        <div class="field">
          <div class="label-row">
            <label for="{uid}-desc">Descrição</label>
            <span id="{uid}-count" class="counter num" class:over={descLen > NODE_DESC_MAX}>{descLen}/{NODE_DESC_MAX}</span>
          </div>
          <input
            id="{uid}-desc"
            class="input"
            maxlength={NODE_DESC_MAX}
            autocomplete="off"
            placeholder="Ex.: São Paulo, 1 GB, bots de música"
            bind:value={description}
            aria-describedby="{uid}-count"
          />
        </div>
      </fieldset>

      <fieldset class="account" disabled={busy}>
        <div class="field">
          <label for="{uid}-acc">Conta <span class="opt">(opcional)</span></label>
          <div class="acc-input">
            <i class="bi bi-person-badge" aria-hidden="true"></i>
            <input
              id="{uid}-acc"
              class="input"
              maxlength={NODE_ACCOUNT_MAX}
              autocomplete="off"
              list="{uid}-accounts"
              placeholder="Ex.: Oracle — conta 1"
              bind:value={account}
              aria-describedby="{uid}-acc-hint"
            />
          </div>
          <datalist id="{uid}-accounts">
            {#each accounts as a (a)}<option value={a}></option>{/each}
          </datalist>
          <p id="{uid}-acc-hint" class="hint">
            A conta da nuvem onde esta VPS foi criada. Os backups de um bot vão para uma máquina de outra conta,
            assim uma conta perdida não leva as cópias junto.
          </p>
        </div>
      </fieldset>

      <fieldset class="picker" disabled={busy}>
        <legend class="label">Ícone</legend>
        <div class="icons">
          {#each icons as cls (cls)}
            <label class="icon-opt" title={iconLabel(cls)}>
              <input class="sr-only" type="radio" name="{uid}-icon" value={cls} bind:group={icon} />
              <i class="bi {cls}" aria-hidden="true"></i>
              <span class="sr-only">{iconLabel(cls)}</span>
            </label>
          {/each}
        </div>
      </fieldset>

      <fieldset class="picker" disabled={busy}>
        <legend class="label">Cor</legend>
        <div class="colors">
          {#each NODE_COLORS as c (c.value)}
            <label class="swatch" title={c.label} style="--sw: {c.value}">
              <input class="sr-only" type="radio" name="{uid}-color" value={c.value} bind:group={color} />
              <span class="chip" aria-hidden="true"><i class="bi bi-check2"></i></span>
              <span class="sr-only">{c.label}</span>
            </label>
          {/each}
          <label class="swatch native" class:custom title="Outra cor" style="--sw: {color}">
            <input type="color" bind:value={color} aria-label="Outra cor" />
            <i class="bi bi-eyedropper" aria-hidden="true"></i>
          </label>
        </div>
      </fieldset>

      {#if error}<p class="form-error" role="alert">{error}</p>{/if}

      <div class="buttons">
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={() => (open = false)}>Cancelar</button>
        <button class="btn btn-primary" type="submit" disabled={busy}>
          <i class="bi bi-check2" aria-hidden="true"></i>{busy ? 'Salvando…' : 'Salvar'}
        </button>
      </div>
    </form>
  {/if}
</Modal>

<style>
  .form {
    display: grid;
    gap: 20px;
  }
  fieldset {
    min-width: 0;
    margin: 0;
    padding: 0;
    border: 0;
  }
  .preview {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 16px;
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background:
      radial-gradient(120% 140% at 0% 0%, rgb(255 255 255 / 0.04), transparent 60%),
      var(--bg);
  }
  .pv-text {
    display: grid;
    flex: 1;
    min-width: 0;
  }
  .pv-text strong,
  .pv-text span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pv-text span {
    color: var(--muted);
    font-size: 0.84rem;
  }
  .pv-side {
    display: grid;
    justify-items: end;
    gap: 6px;
    min-width: 0;
  }
  .pv-acc {
    max-width: 200px;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .pv-ip {
    color: var(--muted);
    font-size: 0.8rem;
  }
  .opt {
    color: var(--muted);
    font-weight: 400;
  }
  .acc-input {
    position: relative;
  }
  .acc-input .bi {
    position: absolute;
    top: 50%;
    left: 12px;
    color: var(--faint);
    transform: translateY(-50%);
    pointer-events: none;
  }
  .acc-input .input {
    padding-left: 36px;
  }
  .grid2 {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1.4fr);
    gap: 14px;
  }
  .label-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 8px;
  }
  .counter {
    color: var(--muted);
    font-size: 0.75rem;
  }
  .counter.over {
    color: var(--bad-ink);
  }
  .picker {
    display: grid;
    gap: 10px;
  }
  .picker legend {
    float: left;
    margin-bottom: 10px;
  }
  .icons {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(42px, 1fr));
    gap: 6px;
    clear: both;
  }
  .icon-opt {
    display: grid;
    place-items: center;
    aspect-ratio: 1;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
    color: var(--muted);
    font-size: 1.1rem;
    cursor: pointer;
    transition:
      background var(--t-fast),
      border-color var(--t-fast),
      color var(--t-fast),
      transform var(--t-fast) var(--ease);
  }
  .icon-opt:hover {
    border-color: var(--border-strong);
    color: var(--text);
  }
  .icon-opt:active {
    transform: scale(0.94);
  }
  .icon-opt:has(input:checked) {
    border-color: var(--text);
    background: var(--raised);
    color: var(--text);
  }
  .icon-opt:has(input:focus-visible),
  .swatch:has(input:focus-visible) {
    outline: 2px solid var(--text);
    outline-offset: 2px;
  }
  .colors {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    clear: both;
  }
  .swatch {
    position: relative;
    display: grid;
    place-items: center;
    width: 34px;
    height: 34px;
    border-radius: 50%;
    cursor: pointer;
  }
  .chip {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: 50%;
    background: var(--sw);
    box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.12);
    color: transparent;
    font-size: 0.9rem;
    transition:
      transform var(--t-fast) var(--ease),
      box-shadow var(--t-fast);
  }
  .swatch:hover .chip {
    transform: scale(1.08);
  }
  .swatch:has(input:checked) .chip {
    box-shadow:
      0 0 0 2px var(--surface),
      0 0 0 4px var(--sw);
    color: color-mix(in srgb, var(--sw) 20%, #0a0a0a);
  }
  .native {
    border: 1px dashed var(--border-strong);
    color: var(--muted);
    overflow: hidden;
  }
  .native.custom {
    border: 0;
    background: var(--sw);
    box-shadow:
      0 0 0 2px var(--surface),
      0 0 0 4px var(--sw);
    color: color-mix(in srgb, var(--sw) 20%, #0a0a0a);
  }
  .native input {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    opacity: 0;
    cursor: pointer;
  }
  .native .bi {
    pointer-events: none;
  }
  .buttons {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }
  @media (max-width: 560px) {
    .grid2 {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
