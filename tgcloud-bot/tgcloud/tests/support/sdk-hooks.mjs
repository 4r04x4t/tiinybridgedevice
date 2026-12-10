// Module resolve hook for the node tests: the handlers import the platform
// modules 'sdk' and 'sdk/db', which exist only inside Telegram Serverless.
// The tests point them at the in-memory fakes next to this file.
const FAKES = {
  sdk: new URL('./fake-sdk.mjs', import.meta.url).href,
  'sdk/db': new URL('./fake-sdk-db.mjs', import.meta.url).href,
};

export async function resolve(specifier, context, nextResolve) {
  if (FAKES[specifier]) {
    return { url: FAKES[specifier], shortCircuit: true };
  }
  return nextResolve(specifier, context);
}
