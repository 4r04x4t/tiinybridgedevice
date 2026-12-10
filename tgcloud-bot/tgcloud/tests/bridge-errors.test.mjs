import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

const { callBridge } = await loadModule('lib/bridge.js');
const { default: onCallback } = await loadModule('handlers/callback_query.js');
const { default: onInline } = await loadModule('handlers/inline_query.js');

const ADMIN = 7;
const LONG_BODY = JSON.stringify({ error: { message: `upstream failed: ${'x'.repeat(5000)}`, type: 'server_error' } });
let updateId = 300;

function setup(fetchImpl) {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [{ userId: ADMIN, role: 'admin' }];
  sdk.state.fetchImpl = fetchImpl;
}

async function bridgeError() {
  try {
    await callBridge('/health');
  } catch (error) {
    return error.message;
  }
  assert.fail('callBridge did not throw');
}

test('bridge errors are short and never echo the whole body', async (t) => {
  t.mock.method(console, 'error', () => {});
  setup(async () => sdk.jsonResponse(502, LONG_BODY));
  let message = await bridgeError();
  assert.ok(message.length <= 200, `length ${message.length}`);
  assert.match(message, /^Bridge HTTP 502: upstream failed: x+/);

  setup(async () => sdk.jsonResponse(401, { error: { message: 'invalid bridge token', type: 'auth' } }));
  assert.equal(await bridgeError(), 'Bridge HTTP 401: invalid bridge token');

  setup(async () => sdk.jsonResponse(502, '<html><body>Bad gateway from tunnel 100.64.0.9</body></html>'));
  assert.equal(await bridgeError(), 'Bridge HTTP 502');

  setup(async () => { throw new Error('connect ECONNREFUSED 100.64.0.9:443'); });
  message = await bridgeError();
  assert.doesNotMatch(message, /100\.64/);
  assert.match(message, /unreachable/i);
});

test('an error body is read only up to a bound', async (t) => {
  t.mock.method(console, 'error', () => {});
  let sent = 0;
  const chunk = new Uint8Array(16 * 1024).fill(120);
  const body = new ReadableStream({
    pull(controller) {
      if (sent >= 4 * 1024 * 1024) { controller.close(); return; }
      sent += chunk.length;
      controller.enqueue(chunk);
    },
  });
  setup(async () => new Response(body, { status: 500 }));
  const message = await bridgeError();
  assert.equal(message, 'Bridge HTTP 500');
  assert.ok(sent <= 128 * 1024, `read ${sent} bytes`);
});

test('a failed menu button answers within the callback text limit and never rejects', async (t) => {
  t.mock.method(console, 'error', () => {});
  setup(async () => sdk.jsonResponse(502, LONG_BODY));
  sdk.state.apiImpl.answerCallbackQuery = async ({ text }) => {
    if (String(text).length > 200) throw new Error('Bad Request: MESSAGE_TOO_LONG');
    return true;
  };
  updateId += 1;
  const query = { id: 'q1', from: { id: ADMIN }, message: { chat: { id: ADMIN } }, data: 'menu:status' };
  await onCallback(query, { update: { update_id: updateId } });
  const [answer] = sdk.callsOf('answerCallbackQuery');
  assert.ok(answer.text.length <= 200);

  sdk.state.apiImpl.answerCallbackQuery = async () => { throw new Error('query is too old'); };
  updateId += 1;
  await onCallback({ ...query, id: 'q2' }, { update: { update_id: updateId } });
});

test('an inline answer never carries bridge error details', async (t) => {
  t.mock.method(console, 'error', () => {});
  setup(async () => sdk.jsonResponse(401, { error: { message: 'invalid bridge token', type: 'auth' } }));
  updateId += 1;
  await onInline({ id: 'i1', from: { id: ADMIN }, query: 'hello' }, { update: { update_id: updateId } });
  const [answer] = sdk.callsOf('answerInlineQuery');
  const text = answer.results[0].input_message_content.message_text;
  assert.doesNotMatch(text, /Bridge HTTP|token|401/);
  assert.match(text, /unavailable/i);
});
