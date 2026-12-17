// The file editor (CodeMirror 6). This module is only ever loaded with import() when a file is
// opened, so none of CodeMirror lands in the main bundle; each language is a further chunk,
// loaded for the file being edited. Nothing here uses eval, so the panel's CSP holds;
// CodeMirror's own styles are injected as <style> (allowed by style-src 'unsafe-inline').
import { basicSetup } from 'codemirror'
import { EditorView, keymap } from '@codemirror/view'
import { Compartment, EditorState } from '@codemirror/state'
import { indentWithTab } from '@codemirror/commands'
import { HighlightStyle, StreamLanguage, syntaxHighlighting } from '@codemirror/language'
import { tags as t } from '@lezer/highlight'

// The panel's palette (app.css): near-black surfaces, neutral greys, and the status hues
// softened for text.
const C = {
  bg: '#0a0a0a',
  gutter: '#0f0f0f',
  surface: '#141414',
  raised: '#1c1c1c',
  border: '#262626',
  text: '#e5e5e5',
  bright: '#fafafa',
  muted: '#a3a3a3',
  faint: '#737373',
  blue: '#93c5fd',
  green: '#86efac',
  amber: '#fcd34d',
  red: '#fca5a5',
  violet: '#c4b5fd',
}

const theme = EditorView.theme(
  {
    '&': { height: '100%', color: C.text, backgroundColor: C.bg, fontSize: '13px' },
    '.cm-scroller': { fontFamily: "'JetBrains Mono Variable', 'JetBrains Mono', ui-monospace, monospace", lineHeight: '1.6' },
    '.cm-content': { caretColor: C.bright, padding: '10px 0' },
    '.cm-line': { padding: '0 16px 0 8px' },
    '&.cm-focused': { outline: 'none' },
    '.cm-cursor, .cm-dropCursor': { borderLeftColor: C.bright, borderLeftWidth: '2px' },
    '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, ::selection': {
      backgroundColor: 'rgb(250 250 250 / 0.14)',
    },
    '.cm-activeLine': { backgroundColor: 'rgb(255 255 255 / 0.03)' },
    '.cm-gutters': { backgroundColor: C.gutter, color: C.faint, border: 'none', borderRight: `1px solid ${C.border}` },
    '.cm-activeLineGutter': { backgroundColor: 'rgb(255 255 255 / 0.04)', color: C.muted },
    '.cm-lineNumbers .cm-gutterElement': { padding: '0 10px 0 14px' },
    '.cm-foldPlaceholder': { backgroundColor: C.raised, border: `1px solid ${C.border}`, color: C.muted, borderRadius: '4px' },
    '.cm-matchingBracket, .cm-nonmatchingBracket': { backgroundColor: 'rgb(250 250 250 / 0.1)', outline: `1px solid ${C.border}` },
    '.cm-searchMatch': { backgroundColor: 'rgb(245 158 11 / 0.22)', outline: '1px solid rgb(245 158 11 / 0.4)' },
    '.cm-searchMatch.cm-searchMatch-selected': { backgroundColor: 'rgb(245 158 11 / 0.4)' },
    '.cm-selectionMatch': { backgroundColor: 'rgb(255 255 255 / 0.07)' },
    '.cm-panels': { backgroundColor: C.surface, color: C.text },
    '.cm-panels.cm-panels-bottom': { borderTop: `1px solid ${C.border}` },
    '.cm-panels.cm-panels-top': { borderBottom: `1px solid ${C.border}` },
    '.cm-panel.cm-search': { padding: '8px 12px', fontFamily: "'Inter Variable', Inter, system-ui, sans-serif" },
    '.cm-panel input, .cm-panel button, .cm-textfield, .cm-button': { fontFamily: 'inherit', fontSize: '12.5px' },
    '.cm-textfield': {
      backgroundColor: C.bg,
      border: `1px solid ${C.border}`,
      borderRadius: '6px',
      color: C.text,
      padding: '4px 8px',
    },
    '.cm-textfield:focus': { borderColor: C.muted, outline: 'none' },
    '.cm-button': {
      backgroundImage: 'none',
      backgroundColor: C.raised,
      border: `1px solid ${C.border}`,
      borderRadius: '6px',
      color: C.text,
      padding: '4px 10px',
    },
    '.cm-button:hover': { borderColor: C.faint },
    '.cm-panel.cm-search label': { color: C.muted, fontSize: '12.5px' },
    '.cm-panel button[name=close]': { color: C.muted, fontSize: '16px' },
    '.cm-tooltip': { backgroundColor: C.raised, border: `1px solid ${C.border}`, borderRadius: '8px', color: C.text },
    '.cm-tooltip-autocomplete > ul > li[aria-selected]': { backgroundColor: 'rgb(250 250 250 / 0.1)', color: C.bright },
    '.cm-specialChar': { color: C.red },
  },
  { dark: true },
)

const highlight = HighlightStyle.define([
  { tag: [t.keyword, t.controlKeyword, t.moduleKeyword, t.operatorKeyword, t.definitionKeyword], color: C.blue },
  { tag: [t.string, t.special(t.string), t.regexp, t.character], color: C.green },
  { tag: [t.number, t.bool, t.null, t.atom, t.unit], color: C.amber },
  { tag: [t.comment, t.lineComment, t.blockComment, t.docComment], color: C.faint, fontStyle: 'italic' },
  { tag: [t.propertyName, t.attributeName], color: C.violet },
  { tag: [t.function(t.variableName), t.function(t.propertyName), t.definition(t.function(t.variableName))], color: C.bright },
  { tag: [t.typeName, t.className, t.namespace, t.tagName], color: C.red },
  { tag: [t.definition(t.variableName), t.self], color: C.bright },
  { tag: [t.variableName, t.labelName], color: C.text },
  { tag: [t.operator, t.punctuation, t.separator, t.bracket, t.derefOperator], color: C.muted },
  { tag: t.meta, color: C.muted },
  { tag: t.heading, color: C.bright, fontWeight: '700' },
  { tag: t.strong, color: C.bright, fontWeight: '700' },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: t.link, color: C.blue, textDecoration: 'underline' },
  { tag: t.url, color: C.blue },
  { tag: [t.quote, t.monospace], color: C.green },
  { tag: t.strikethrough, textDecoration: 'line-through' },
  { tag: t.invalid, color: '#f87171' },
])

// pt-BR for the search panel, go-to-line and folding.
const phrases = EditorState.phrases.of({
  Find: 'Buscar',
  Replace: 'Substituir',
  next: 'próximo',
  previous: 'anterior',
  all: 'todos',
  'match case': 'diferenciar maiúsculas',
  'by word': 'palavra inteira',
  regexp: 'expressão regular',
  replace: 'substituir',
  'replace all': 'substituir todos',
  close: 'fechar',
  'current match': 'resultado atual',
  'on line': 'na linha',
  'replaced match on line $': 'resultado substituído na linha $',
  'replaced $ matches': '$ resultados substituídos',
  'Go to line': 'Ir para a linha',
  go: 'ir',
  'Folded lines': 'Linhas recolhidas',
  'Unfolded lines': 'Linhas expandidas',
  'folded code': 'código recolhido',
  unfold: 'expandir',
  'Fold line': 'Recolher linha',
  'Unfold line': 'Expandir linha',
  'Control character': 'Caractere de controle',
})

const LANGS = {
  javascript: () => import('@codemirror/lang-javascript').then((m) => m.javascript({ jsx: true })),
  typescript: () => import('@codemirror/lang-javascript').then((m) => m.javascript({ jsx: true, typescript: true })),
  json: () => import('@codemirror/lang-json').then((m) => m.json()),
  python: () => import('@codemirror/lang-python').then((m) => m.python()),
  markdown: () => import('@codemirror/lang-markdown').then((m) => m.markdown()),
  yaml: () => import('@codemirror/lang-yaml').then((m) => m.yaml()),
  properties: () => import('@codemirror/legacy-modes/mode/properties').then((m) => StreamLanguage.define(m.properties)),
}

async function loadLanguage(lang) {
  const load = LANGS[lang]
  if (!load) return []
  try {
    return await load()
  } catch {
    return [] // plain text beats no editor
  }
}

/**
 * createEditor(parent, {doc, lang, wrap, onChange, onCursor}) → handle. onChange(dirty) runs on
 * every edit; onCursor({line, col}) when the selection moves. handle.markClean() makes the
 * current text the saved one.
 */
export async function createEditor(parent, { doc, lang, wrap = false, onChange, onCursor }) {
  const language = await loadLanguage(lang)
  const wrapping = new Compartment()
  let clean = null
  const view = new EditorView({
    parent,
    state: EditorState.create({
      doc,
      extensions: [
        basicSetup,
        keymap.of([indentWithTab]),
        theme,
        syntaxHighlighting(highlight),
        phrases,
        language,
        wrapping.of(wrap ? EditorView.lineWrapping : []),
        EditorView.contentAttributes.of({ 'aria-label': 'Conteúdo do arquivo', spellcheck: 'false' }),
        EditorView.updateListener.of((u) => {
          if (u.docChanged) onChange?.(!u.state.doc.eq(clean))
          if (u.selectionSet || u.docChanged) {
            const head = u.state.selection.main.head
            const line = u.state.doc.lineAt(head)
            onCursor?.({ line: line.number, col: head - line.from + 1 })
          }
        }),
      ],
    }),
  })
  clean = view.state.doc
  return {
    view,
    text: () => view.state.doc.toString(),
    lines: () => view.state.doc.lines,
    isDirty: () => !view.state.doc.eq(clean),
    markClean() {
      clean = view.state.doc
      onChange?.(false)
    },
    /** Replaces the whole text (a reload) and marks it saved. */
    reset(text) {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } })
      clean = view.state.doc
      onChange?.(false)
    },
    setWrap(on) {
      view.dispatch({ effects: wrapping.reconfigure(on ? EditorView.lineWrapping : []) })
    },
    focus: () => view.focus(),
    destroy: () => view.destroy(),
  }
}
