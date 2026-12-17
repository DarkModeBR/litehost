<script>
  // A segmented meter, like the LED bars on rack hardware. value/max in any unit;
  // detail is the human text ("80 MB de 128 MB"). Unknown value → dimmed empty meter.
  let { label, value = null, max = null, detail = '', emptyText = 'sem dados', segments = 20, compact = false } = $props()

  const known = $derived(value !== null && value !== undefined && max > 0)
  const ratio = $derived(known ? Math.min(Math.max(value / max, 0), 1) : 0)
  const lit = $derived(known && value > 0 ? Math.max(1, Math.round(ratio * segments)) : 0)
  const level = $derived(ratio >= 0.9 ? 'hot' : ratio >= 0.7 ? 'warn' : 'normal')
</script>

<div class="usage" class:compact class:unknown={!known}>
  <div class="head">
    <span class="label">{label}</span>
    <span class="detail num">{known ? detail : emptyText}</span>
  </div>
  <div
    class="track {level}"
    role="meter"
    aria-label={label}
    aria-valuemin="0"
    aria-valuemax={known ? max : 100}
    aria-valuenow={known ? Math.min(value, max) : 0}
    aria-valuetext={known ? detail : emptyText}
  >
    {#each { length: segments } as _, i}
      <span class:on={i < lit}></span>
    {/each}
  </div>
</div>

<style>
  .usage {
    display: grid;
    gap: 6px;
    min-width: 0;
  }
  .head {
    display: flex;
    justify-content: space-between;
    gap: 8px;
    font-size: 0.8rem;
  }
  .label {
    color: var(--muted);
  }
  .detail {
    color: var(--text);
    white-space: nowrap;
  }
  .unknown .detail {
    color: var(--faint);
  }
  .track {
    display: grid;
    grid-auto-flow: column;
    grid-auto-columns: 1fr;
    gap: 2px;
    height: 8px;
  }
  .compact .track {
    height: 6px;
  }
  .track span {
    border-radius: 1px;
    background: var(--line);
  }
  .track span.on {
    background: var(--meter);
  }
  .track.warn span.on {
    background: var(--meter-warn);
  }
  .track.hot span.on {
    background: var(--meter-hot);
  }
</style>
