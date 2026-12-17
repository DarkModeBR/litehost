<script>
  import { meterLevel } from '../lib/format.js'

  // A slim meter: white fill, amber above 75 %, red above 90 %. value/max in any unit;
  // detail is the human text ("80 MB de 128 MB"). Unknown value → empty track and emptyText.
  let { label, icon = '', value = null, max = null, detail = '', emptyText = 'sem dados', compact = false } = $props()

  const known = $derived(value !== null && value !== undefined && max > 0)
  const ratio = $derived(known ? Math.min(Math.max(value / max, 0), 1) : 0)
  const level = $derived(meterLevel(ratio))
</script>

<div class="usage" class:compact class:unknown={!known}>
  <div class="head">
    <span class="label">{#if icon}<i class="bi {icon}" aria-hidden="true"></i>{/if}{label}</span>
    <span class="detail num">{known ? detail : emptyText}</span>
  </div>
  <div
    class="track"
    role="meter"
    aria-label={label}
    aria-valuemin="0"
    aria-valuemax={known ? max : 100}
    aria-valuenow={known ? Math.min(value, max) : 0}
    aria-valuetext={known ? detail : emptyText}
  >
    <span class="fill {level}" style="width: {(ratio * 100).toFixed(2)}%"></span>
  </div>
</div>

<style>
  .usage {
    display: grid;
    gap: 7px;
    min-width: 0;
  }
  .head {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    gap: 8px;
    font-size: 0.8125rem;
  }
  .label {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--muted);
  }
  .detail {
    overflow: hidden;
    color: var(--text);
    font-weight: 550;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .unknown .detail {
    color: var(--muted);
    font-weight: 450;
  }
  .track {
    height: 6px;
    overflow: hidden;
    border-radius: var(--r-pill);
    background: var(--meter-track);
  }
  .compact .track {
    height: 4px;
  }
  .fill {
    display: block;
    height: 100%;
    border-radius: inherit;
    background: var(--meter);
    transition:
      width 400ms var(--ease),
      background var(--t);
  }
  .fill.warn {
    background: var(--meter-warn);
  }
  .fill.hot {
    background: var(--meter-hot);
  }
</style>
