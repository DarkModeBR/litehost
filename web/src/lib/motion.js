// Motion that respects "reduce motion": Svelte transitions don't check it on their own.

export function prefersReducedMotion(matchMedia = globalThis.matchMedia) {
  try {
    return !!matchMedia?.('(prefers-reduced-motion: reduce)')?.matches
  } catch {
    return false
  }
}

/** motion(180) → 180, or 0 when the user asked for reduced motion. */
export function motion(ms, reduced = prefersReducedMotion()) {
  return reduced ? 0 : ms
}
