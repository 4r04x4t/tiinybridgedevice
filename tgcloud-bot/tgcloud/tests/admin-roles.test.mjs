import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

const { isAdminRequest, userRole } = await loadModule('lib/utils.js');
const { default: onMessage } = await loadModule('handlers/message.js');
const { default: onCallback } = await loadModule('handlers/callback_query.js');
const { default: approvalsEndpoint } = await loadModule('endpoints/approvals.js');
const { default: commandEndpoint } = await loadModule('endpoints/command.js');

const ADMIN = 7;
const USER = 8;
const GROUP = -1001;
const ADMIN_ONLY = /only for bot admins, in a private chat/;
let updateId = 100;

function setup() {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [
    { userId: ADMIN, role: 'admin' },
    { userId: USER, role: 'user' },
  ];
  sdk.state.fetchImpl = async () => sdk.jsonResponse(200, { reply: 'ran', status: 'ok' });
}

function send(text, userId, chatId = userId) {
  updateId += 1;
  const message = { message_id: 5, from: { id: userId }, chat: { id: chatId }, text };
  return onMessage(message, { update: { update_id: updateId } });
}

function press(data, userId, chatId = userId) {
  updateId += 1;
  const query = { id: `q${updateId}`, from: { id: userId }, message: { chat: { id: chatId } }, data };
  return onCallback(query, { update: { update_id: updateId } });
}

function lastReply() {
  const replies = sdk.callsOf('sendMessage');
  return replies.length ? replies[replies.length - 1].text : '';
}

test('roles: configured IDs and admin rows are admins, other rows are users', () => {
  assert.equal(userRole(7, [7], []), 'admin');
  assert.equal(userRole(8, [], [{ userId: 8, role: 'admin' }]), 'admin');
  assert.equal(userRole(9, [], [{ userId: 9, role: 'user' }]), 'user');
  assert.equal(userRole(10, [], [{ userId: 10 }]), 'user');
  assert.equal(userRole(11, [], []), null);
  assert.equal(userRole(undefined, [7], []), null);
});

test('admin requests mirror the bridge user command list', () => {
  for (const text of ['/logs', '/setup a b', '/Interrupt', '/set x y', '/ask /logs', '/hf_del m']) {
    assert.equal(isAdminRequest(text), true, text);
  }
  for (const text of ['/status', '/models', '/usage', '/Ask hello', '/donate', 'hello', '/help@bot']) {
    assert.equal(isAdminRequest(text), false, text);
  }
});

test('a user cannot run admin commands or /setup', async () => {
  setup();
  for (const text of ['/logs', '/interrupt', '/ask /settings', '/Set system_prompt x']) {
    await send(text, USER);
    assert.match(lastReply(), ADMIN_ONLY, text);
  }
  await send('/setup https://other.example placeholder', USER);
  assert.match(lastReply(), ADMIN_ONLY);
  assert.equal(sdk.state.kv.get('bridge_url'), 'https://bridge.example');
  assert.equal(sdk.state.kv.has('admin_chat_id'), false);
  assert.equal(sdk.callsOf('fetch').length, 0);
});

test('an admin may run admin commands only in a private chat', async () => {
  setup();
  await send('/logs', ADMIN, GROUP);
  assert.match(lastReply(), ADMIN_ONLY);
  await send('/setup https://other.example placeholder', ADMIN, GROUP);
  assert.equal(sdk.state.kv.get('bridge_url'), 'https://bridge.example');
  assert.equal(sdk.callsOf('fetch').length, 0);
  await send('/logs', ADMIN);
  assert.equal(sdk.callsOf('fetch').length, 1);
  assert.equal(lastReply(), 'ran');
});

test('a user may still run user commands', async () => {
  setup();
  await send('/status', USER);
  await send('/whoami', USER, GROUP);
  assert.equal(sdk.callsOf('fetch').length, 2);
});

test('admin buttons and approvals are refused for users', async () => {
  setup();
  sdk.state.kv.set('approval:abc', JSON.stringify({ chatId: USER, command: '/restart', expiresAt: Date.now() + 60000 }));
  for (const data of ['menu:logs', 'menu:bench', 'cfm:xyz', 'cxl:xyz', 's4a:abc']) {
    await press(data, USER);
  }
  assert.equal(sdk.callsOf('fetch').length, 0);
  for (const answer of sdk.callsOf('answerCallbackQuery')) {
    assert.match(answer.text, ADMIN_ONLY);
  }
  await press('menu:status', USER);
  assert.equal(sdk.callsOf('fetch').length, 1);
  await press('menu:logs', ADMIN);
  assert.equal(sdk.callsOf('fetch').length, 2);
});

test('Mini App approvals and model commands need an admin', async () => {
  setup();
  await assert.rejects(approvalsEndpoint({}, { user: { id: USER } }), sdk.EndpointError);
  await assert.rejects(commandEndpoint({ command: '/load m' }, { user: { id: USER } }), sdk.EndpointError);
  assert.equal(sdk.callsOf('fetch').length, 0);
  await approvalsEndpoint({}, { user: { id: ADMIN } });
  await commandEndpoint({ command: '/load m' }, { user: { id: ADMIN } });
  assert.equal(sdk.callsOf('fetch').length, 2);
});
