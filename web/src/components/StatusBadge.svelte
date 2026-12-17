<script>
  import { statusLabel, statusTone } from '../lib/format.js'

  let { status } = $props()
  const tone = $derived(statusTone(status))
  // Running things breathe; transitional states blink.
  const motionClass = $derived(tone === 'ok' ? 'pulse' : tone === 'busy' || tone === 'warn' ? 'blink' : '')
</script>

<span class="badge {tone}">
  <span class="dot {tone} {motionClass}" aria-hidden="true"></span>
  {statusLabel(status)}
</span>

<style>
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    padding: 3px 10px 3px 9px;
    border: 1px solid transparent;
    border-radius: var(--r-pill);
    font-size: 0.78rem;
    font-weight: 600;
    line-height: 1.4;
    white-space: nowrap;
  }
  /* Scoped to the badge: the dot inside shares the tone class and must stay solid (app.css .dot). */
  .badge.ok { color: var(--ok-ink); background: var(--ok-bg); border-color: rgb(34 197 94 / 0.2); }
  .badge.warn { color: var(--warn-ink); background: var(--warn-bg); border-color: rgb(245 158 11 / 0.2); }
  .badge.busy { color: var(--busy-ink); background: var(--busy-bg); border-color: rgb(59 130 246 / 0.22); }
  .badge.bad { color: var(--bad-ink); background: var(--bad-bg); border-color: rgb(239 68 68 / 0.22); }
  .badge:is(.idle, .off) { color: var(--idle-ink); background: var(--idle-bg); border-color: rgb(115 115 115 / 0.22); }
</style>
