// Shared by the update dialog and the version rollback: what an update preview means for the
// bot's data files.

/** pluralize(2, 'arquivo', 'arquivos') → "2 arquivos"; 1 → "1 arquivo". */
export function pluralize(k, one, many) {
  return k === 1 ? `1 ${one}` : `${k} ${many}`
}

/**
 * normalizePreview(res) → {conflicts, conflictCount, dataFileCount, detection} from a preview
 * response (the lists are capped by the agent; the counts are not).
 */
export function normalizePreview(res) {
  const conflicts = res?.conflicts ?? []
  return {
    conflicts,
    conflictCount: Math.max(res?.conflictCount ?? 0, conflicts.length),
    dataFileCount: res?.dataFileCount ?? 0,
    detection: res?.detection,
  }
}

/**
 * summarize(preview, overwrite, replaceAll) → {chosen, kept, allChecked}:
 * chosen = listed conflicts the user ticked, kept = data files that stay, allChecked = every listed one ticked.
 */
export function summarize(preview, overwrite, replaceAll) {
  if (!preview) return { chosen: [], kept: 0, allChecked: false }
  const chosen = preview.conflicts.filter((p) => overwrite?.[p])
  return {
    chosen,
    kept: replaceAll ? 0 : Math.max(preview.dataFileCount - chosen.length, 0),
    allChecked: preview.conflicts.length > 0 && chosen.length === preview.conflicts.length,
  }
}

/** applyBody(preview, overwrite, replaceAll) → the {overwrite, replaceAll} the update/apply endpoints read. */
export function applyBody(preview, overwrite, replaceAll) {
  return { overwrite: replaceAll ? [] : summarize(preview, overwrite, false).chosen, replaceAll }
}
