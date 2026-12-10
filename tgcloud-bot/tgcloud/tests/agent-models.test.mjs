import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

// tgcloud forwards every request with the admin bridge token. An agent model
// in /model and the Mini App is refused here for everyone but an admin in a
// private chat, like Go parseTiinyAgentModel plus tgSenderIsNonAdmin. The fake
// bridge below does not echo "sender_admin", as an older bridge that ignores
// the field: /research and agent presets are then refused too
// (sender-admin.test.mjs covers a bridge that honours it).
const { isAgentModel } = await loadModule('lib/utils.js');
const { default: onMessage } = await loadModule('handlers/message.js');
const { default: askEndpoint } = await loadModule('endpoints/ask.js');
const { default: settingsEndpoint } = await loadModule('endpoints/settings.js');

const ADMIN = 7;
const USER = 9;
const GROUP = -1002;
const AGENT_ONLY = /Agent models \(tiiny-agent:\.\.\.\) can only be selected by a bot admin/;
const ADMIN_ONLY = /only for bot admins, in a private chat/;
const PRESETS = { presets: [{ name: 'ops', model: 'Tiiny-Agent:ops' }, { name: 'plain', model: 'llama3' }] };
let updateId = 300;

function setup() {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [
    { userId: ADMIN, role: 'admin' },
    { userId: USER, role: 'user' },
  ];
  sdk.state.fetchImpl = async (url) => (url.endsWith('/router/presets')
    ? sdk.jsonResponse(200, PRESETS)
    : sdk.jsonResponse(200, { reply: 'ran', choices: [{ message: { content: 'hi' } }] }));
}

async function send(text, userId, chatId = userId) {
  updateId += 1;
  const before = sdk.callsOf('sendMessage').length;
  const message = { message_id: 5, from: { id: userId }, chat: { id: chatId }, text };
  await onMessage(message, { update: { update_id: updateId } });
  return sdk.callsOf('sendMessage').slice(before).map((m) => m.text).join('\n');
}

// forwarded lists the commands sent to the bridge, without the /whoami probe
// that asks whether it honours "sender_admin".
function forwarded() {
  return sdk.callsOf('fetch')
    .filter((call) => call.url.endsWith('/router/telegram/command'))
    .map((call) => JSON.parse(call.init.body).text)
    .filter((text) => text !== '/whoami');
}

test('agent models are recognised like Go parseTiinyAgentModel', () => {
  for (const model of ['tiiny-agent', ' TIINY-AGENT ', 'Tiiny-Agent:ops', 'tiiny-agent:', 'tiiny-agent: web x', 'TİİNY-agent:x']) {
    assert.equal(isAgentModel(model), true, model);
  }
  for (const model of ['', 'llama3', 'tiiny-agentx', 'my-tiiny-agent:x', 'tiiny agent', undefined]) {
    assert.equal(isAgentModel(model), false, String(model));
  }
});

test('a user cannot pick an agent model with /model', async () => {
  setup();
  for (const text of ['/model tiiny-agent:ops', '/Model@my_bot TIINY-AGENT', '/ask /model tiiny-agent:web']) {
    assert.match(await send(text, USER), AGENT_ONLY, text);
  }
  assert.match(await send('/model tiiny-agent:ops', ADMIN, GROUP), AGENT_ONLY);
  assert.equal(sdk.callsOf('fetch').length, 0);
  await send('/model llama3', USER);
  await send('/model tiiny-agent:ops', ADMIN);
  assert.deepEqual(forwarded(), ['/model llama3', '/model tiiny-agent:ops']);
});

test('with an older bridge a user cannot use a preset with an agent model', async () => {
  setup();
  assert.match(await send('/preset use ops', USER), AGENT_ONLY);
  assert.deepEqual(forwarded(), []);
  await send('/preset use plain', USER);
  await send('/preset use ops', ADMIN);
  assert.deepEqual(forwarded(), ['/preset use plain', '/preset use ops']);
});

test('with an older bridge /research is only for an admin in a private chat', async () => {
  setup();
  assert.match(await send('/research topic', USER), ADMIN_ONLY);
  assert.match(await send('/Research@my_bot topic', ADMIN, GROUP), ADMIN_ONLY);
  assert.match(await send('/ask /research topic', USER), ADMIN_ONLY);
  assert.deepEqual(forwarded(), []);
  await send('/research topic', ADMIN);
  assert.deepEqual(forwarded(), ['/research topic']);
});

test('the Mini App ask endpoint refuses agent models for users', async () => {
  setup();
  const user = { user: { id: USER } };
  await assert.rejects(askEndpoint({ prompt: 'hi', model: 'tiiny-agent:ops' }, user), sdk.EndpointError);
  sdk.state.tables.chat_settings = [{ chatId: USER, model: 'TIINY-AGENT' }];
  await assert.rejects(askEndpoint({ prompt: 'hi' }, user), sdk.EndpointError);
  assert.equal(sdk.callsOf('fetch').length, 0);
  await askEndpoint({ prompt: 'hi', model: 'llama3' }, user);
  await askEndpoint({ prompt: 'hi', model: 'tiiny-agent:ops' }, { user: { id: ADMIN } });
  const models = sdk.callsOf('fetch').map((call) => JSON.parse(call.init.body).model);
  assert.deepEqual(models, ['llama3', 'tiiny-agent:ops']);
});

test('the Mini App settings endpoint refuses to save an agent model for users', async () => {
  setup();
  await assert.rejects(settingsEndpoint({ model: ' tiiny-agent:ops' }, { user: { id: USER } }), sdk.EndpointError);
  assert.deepEqual(await settingsEndpoint({ model: 'llama3' }, { user: { id: USER } }), { ok: true });
  assert.deepEqual(await settingsEndpoint({ model: 'tiiny-agent:ops' }, { user: { id: ADMIN } }), { ok: true });
});
