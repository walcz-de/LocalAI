// The entry of the NFON add-on. Its page edits the connections of kind nfon
// (the API key and the K-Account) through the core API, with the signed-in
// person's own session. It uses the host's React, router and i18n through the
// stand-ins of addons/internal/host-compat, like the Jellyfin add-on.
import { requireHost, setSdk } from '../../../internal/host-compat/src/runtime.js'

const NEEDS = ['ui.ConfirmDialog']

export async function createAddon(sdk) {
  requireHost(sdk, NEEDS)
  setSdk(sdk)
  const { createNfon } = await import('./addon.jsx')
  return createNfon(sdk)
}
