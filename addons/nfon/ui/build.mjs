import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import { buildAddonUI } from '../../internal/uibuild/uibuild.mjs'

const here = dirname(fileURLToPath(import.meta.url))

export async function build() {
  // The page keeps the host module names it was written with; the compat
  // directory answers them through the SDK (addons/internal/host-compat).
  // No icon file is committed: the tile is drawn from the colour and the
  // glyph (the glyph set has no telephone; a speech bubble stands for the
  // phone assistants).
  return buildAddonUI({ root: here, name: 'nfon', rgb: [0, 102, 153], glyph: 'chat', compat: resolve(here, '../../internal/host-compat/src') })
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  build().then((dir) => console.log(`built ${dir}`), (e) => { console.error(e); process.exit(1) })
}
