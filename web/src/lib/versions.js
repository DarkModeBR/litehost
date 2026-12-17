// The Versões tab: GET /api/bots/{id}/versions lists the kept zips. available=false marks a
// version whose zip is not on the panel's disk (a panel recovered from a panel backup, which
// does not carry the zips): it can't be previewed or applied (the API answers 410).

/** versionAvailable(v) → whether the version's zip can be used (a missing flag counts as yes). */
export function versionAvailable(v) {
  return !!v && v.available !== false
}
