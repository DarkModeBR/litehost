<script>
  // Native <dialog>: focus trap, Esc and inert background come from the browser.
  // locked = Esc does not close (used while a one-time secret is on screen).
  let { open = $bindable(false), title, locked = false, onclose, children } = $props()
  const titleId = $props.id()
  let dlg

  $effect(() => {
    if (!dlg) return
    if (open && !dlg.open) dlg.showModal()
    else if (!open && dlg.open) dlg.close()
  })
</script>

<dialog
  bind:this={dlg}
  aria-labelledby={titleId}
  oncancel={(e) => locked && e.preventDefault()}
  onclose={() => {
    open = false
    onclose?.()
  }}
>
  <div class="box">
    <h2 id={titleId}>{title}</h2>
    {@render children?.()}
  </div>
</dialog>

<style>
  dialog {
    width: min(560px, calc(100vw - 24px));
    padding: 0;
    border: 1px solid var(--line-strong);
    border-radius: var(--r-md);
    background: var(--surface);
    color: var(--text);
    box-shadow: 0 24px 64px rgb(0 0 0 / 0.55);
  }
  dialog::backdrop {
    background: rgb(8 12 18 / 0.7);
  }
  .box {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 18px;
    padding: 24px;
  }
</style>
