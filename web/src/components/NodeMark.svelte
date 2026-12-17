<script>
  // A machine's icon inside a rounded square tinted with its colour. Both values are checked
  // against the API's patterns (nodes.js) before they reach the class and style attributes.
  import { nodeIcon, nodeColor } from '../lib/nodes.js'

  let { node = null, icon = '', color = '', size = 'md' } = $props() // size: xs | sm | md | lg
  const look = $derived({ icon: icon || node?.icon, color: color || node?.color })
</script>

<span class="mark {size}" style="--node-color: {nodeColor(look)}" aria-hidden="true">
  <i class="bi {nodeIcon(look)}"></i>
</span>

<style>
  .mark {
    display: inline-grid;
    place-items: center;
    flex: none;
    width: 40px;
    height: 40px;
    border: 1px solid color-mix(in srgb, var(--node-color) 32%, transparent);
    border-radius: 11px;
    background: color-mix(in srgb, var(--node-color) 13%, transparent);
    color: var(--node-color);
    font-size: 1.15rem;
    transition:
      background var(--t),
      border-color var(--t),
      color var(--t);
  }
  .lg {
    width: 48px;
    height: 48px;
    border-radius: 13px;
    font-size: 1.35rem;
  }
  .sm {
    width: 28px;
    height: 28px;
    border-radius: 8px;
    font-size: 0.85rem;
  }
  .xs {
    width: 20px;
    height: 20px;
    border-radius: 6px;
    font-size: 0.7rem;
  }
</style>
