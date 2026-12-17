<script>
  // The one "Descartar alterações?" dialog: it answers lib/unsaved.js whenever something
  // (the editor's back button, a tab, another page) would close an editor with unsaved edits.
  import { cancelLeave, confirmLeave, leaveAsk } from '../lib/unsaved.js'
  import Modal from './Modal.svelte'

  let open = $state(false)
  let name = $state('')

  $effect(() => {
    const ask = $leaveAsk
    if (ask) name = ask.name
    open = !!ask
  })
</script>

<Modal bind:open title="Descartar alterações?" icon="bi-exclamation-triangle" onclose={() => $leaveAsk && cancelLeave()}>
  <p class="muted">As alterações em <strong class="mono">{name}</strong> ainda não foram salvas e serão perdidas.</p>
  <div class="dialog-actions">
    <button class="btn" type="button" onclick={cancelLeave}>Continuar editando</button>
    <button class="btn btn-danger" type="button" onclick={confirmLeave}><i class="bi bi-trash" aria-hidden="true"></i>Descartar</button>
  </div>
</Modal>

<style>
  .mono {
    color: var(--text);
    overflow-wrap: anywhere;
  }
  .dialog-actions {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: 8px;
  }
</style>
