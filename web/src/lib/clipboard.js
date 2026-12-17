// Copy that also works on a plain-http panel, where navigator.clipboard does not exist:
// select the element's text and fall back to execCommand('copy').

/** copyText(text, el) → 'copied' | 'selected' (text left selected for Ctrl+C). */
export async function copyText(text, el) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return 'copied'
    }
  } catch {
    // fall through to the selection
  }
  if (!el) return 'selected'
  const range = document.createRange()
  range.selectNodeContents(el)
  const sel = window.getSelection()
  sel.removeAllRanges()
  sel.addRange(range)
  try {
    if (document.execCommand('copy')) return 'copied'
  } catch {
    // leave the selection for Ctrl+C
  }
  return 'selected'
}
