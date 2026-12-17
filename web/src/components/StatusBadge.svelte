<script>
  import { statusLabel, statusTone } from '../lib/format.js'

  let { status } = $props()
  const tone = $derived(statusTone(status))
</script>

<span class="badge {tone}">
  <span class="led {tone}" aria-hidden="true"></span>
  {statusLabel(status)}
</span>

<style>
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 3px 10px 3px 9px;
    border: 1px solid var(--line);
    border-radius: 999px;
    background: var(--ground);
    font-size: 0.82rem;
    font-weight: 550;
    white-space: nowrap;
  }
  .ok { color: #a7f3d0; border-color: #1f5a45; }
  .busy { color: #bfdbfe; border-color: #284a75; }
  .bad { color: #fecaca; border-color: #6b3036; }
  .idle { color: var(--muted); }
  .off { color: #e9d5ff; border-color: #563d78; }
</style>
