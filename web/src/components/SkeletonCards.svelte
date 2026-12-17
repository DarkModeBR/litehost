<script>
  // Placeholder cards while a list loads.
  let { count = 3, label = 'Carregando…' } = $props()
</script>

<div class="card-grid" role="status">
  <span class="sr-only">{label}</span>
  {#each { length: count } as _, i (i)}
    <div class="skeleton-card" aria-hidden="true" style="animation-delay: {i * 60}ms">
      <div class="skeleton-row">
        <span class="skeleton" style="width: 44px; height: 44px; border-radius: 12px"></span>
        <div style="display: grid; gap: 8px; flex: 1">
          <span class="skeleton" style="width: 55%; height: 14px"></span>
          <span class="skeleton" style="width: 35%; height: 11px"></span>
        </div>
      </div>
      <span class="skeleton" style="height: 38px"></span>
      <div style="display: grid; gap: 10px">
        <span class="skeleton" style="width: 100%; height: 6px"></span>
        <span class="skeleton" style="width: 100%; height: 6px"></span>
      </div>
      <div class="skeleton-row">
        <span class="skeleton" style="width: 72px; height: 28px"></span>
        <span class="skeleton" style="width: 72px; height: 28px; margin-left: auto"></span>
      </div>
    </div>
  {/each}
</div>
