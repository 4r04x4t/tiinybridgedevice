// Import this first in a test file, then load the modules under test with
// loadModule(): a static import would resolve 'sdk' before the hook exists.
import { register } from 'node:module';

register('./sdk-hooks.mjs', import.meta.url);

export const sdk = await import('./fake-sdk.mjs');

export function loadModule(relativePath) {
  return import(new URL(`../../${relativePath}`, import.meta.url).href);
}
