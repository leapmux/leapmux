import * as pierreSurfaceModule from '~/lib/pierreSurface'
import { _setDefaultPierreSurfaceModuleForTests } from '~/lib/pierreSurfaceLoader'

// Preload the lazy Pierre surface module for test files that assert
// synchronous Pierre surface mounting; `vitest.setup.ts` resets back to this
// module between tests via `_resetPierreSurfaceLoaderForTests()`.
_setDefaultPierreSurfaceModuleForTests(pierreSurfaceModule)
