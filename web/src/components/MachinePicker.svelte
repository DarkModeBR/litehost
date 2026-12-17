<script>
  // Machine cards to choose where a bot goes (Restore and Move dialogs): icon, name, account,
  // free RAM (the server's placement rule) on a slim meter, and why a machine can't be chosen.
  // choices come from lib/relocate.js machineChoices().
  import { formatMB } from '../lib/format.js'
  import { freeText } from '../lib/relocate.js'
  import NodeMark from './NodeMark.svelte'

  let { choices = [], value = '', onchange, name, legend, currentLabel = 'Máquina atual', disabled = false } = $props()

  // Share of the machine's RAM already taken (bots + reserves), for the meter.
  function taken(c) {
    const total = Number(c.node.totalMb) || 0
    if (!c.online || total <= 0) return 0
    return Math.min(Math.max((total - Math.max(0, c.freeMb)) / total, 0), 1)
  }
  const level = (r) => (r >= 0.9 ? 'hot' : r >= 0.75 ? 'warn' : '')
</script>

<fieldset class="picker" {disabled}>
  <legend class="label">{legend}</legend>
  <div class="opts">
    {#each choices as c (c.id)}
      {@const r = taken(c)}
      <label class="opt" class:off={!c.usable} class:current={c.current}>
        <input
          class="sr-only"
          type="radio"
          {name}
          value={c.id}
          checked={value === c.id}
          disabled={!c.usable}
          onchange={() => onchange?.(c.id)}
        />
        <NodeMark node={c.node} size="sm" />
        <span class="opt-text">
          <strong>{c.current ? `${currentLabel} (${c.node.name})` : c.node.name}</strong>
          <span class="sub">
            {#if c.node.account}<span class="acc"><i class="bi bi-person-badge" aria-hidden="true"></i>{c.node.account}</span>{/if}
            {#if c.reason}
              <span class="why"><i class="bi {c.online ? 'bi-memory' : 'bi-cloud-slash'}" aria-hidden="true"></i>{c.reason}</span>
            {:else if !c.current}
              <span class="num">{freeText(c)}</span>
            {:else}
              <span>o bot já está aqui</span>
            {/if}
          </span>
          {#if c.online && !c.current}
            <span
              class="meter"
              role="meter"
              aria-label="RAM ocupada em {c.node.name}"
              aria-valuemin="0"
              aria-valuemax="100"
              aria-valuenow={Math.round(r * 100)}
              aria-valuetext="{formatMB(Math.max(0, c.freeMb))} livres de {formatMB(c.node.totalMb)}"
            ><span class="fill {level(r)}" style="width: {(r * 100).toFixed(1)}%"></span></span>
          {/if}
        </span>
        <i class="bi bi-check-circle-fill tick" aria-hidden="true"></i>
      </label>
    {/each}
  </div>
</fieldset>

<style>
  .picker {
    display: grid;
    gap: 8px;
    min-width: 0;
    margin: 0;
    padding: 0;
    border: 0;
  }
  .picker legend {
    float: left;
    margin-bottom: 8px;
  }
  .opts {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
    gap: 8px;
    clear: both;
  }
  .opt {
    display: flex;
    align-items: center;
    gap: 12px;
    min-width: 0;
    padding: 11px 12px;
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    background: var(--bg);
    cursor: pointer;
    transition:
      border-color var(--t-fast),
      background var(--t-fast),
      transform var(--t) var(--ease);
  }
  .opt:hover:not(.off) {
    border-color: var(--border-strong);
    transform: translateY(-1px);
  }
  .opt:has(input:checked) {
    border-color: var(--text);
    background: var(--raised);
  }
  .opt:has(input:focus-visible) {
    outline: 2px solid var(--text);
    outline-offset: 2px;
  }
  .opt.off {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .opt-text {
    display: grid;
    gap: 3px;
    flex: 1;
    min-width: 0;
    line-height: 1.35;
  }
  .opt-text strong {
    overflow: hidden;
    font-size: 0.9rem;
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .sub {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 2px 10px;
    color: var(--muted);
    font-size: 0.78rem;
  }
  .acc,
  .why {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
  }
  .why {
    color: var(--warn-ink);
  }
  .opt.off .why {
    color: var(--muted);
  }
  .meter {
    position: relative;
    display: block;
    height: 3px;
    margin-top: 3px;
    overflow: hidden;
    border-radius: var(--r-pill);
    background: var(--meter-track);
  }
  .fill {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: inherit;
    background: var(--meter);
    transition: width var(--t) var(--ease);
  }
  .fill.warn {
    background: var(--meter-warn);
  }
  .fill.hot {
    background: var(--meter-hot);
  }
  .tick {
    flex: none;
    color: var(--text);
    opacity: 0;
    transform: scale(0.6);
    transition:
      opacity var(--t-fast),
      transform var(--t) var(--ease);
  }
  .opt:has(input:checked) .tick {
    opacity: 1;
    transform: none;
  }
</style>
