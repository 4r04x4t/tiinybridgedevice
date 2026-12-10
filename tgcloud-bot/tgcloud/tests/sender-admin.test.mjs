import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

// tgcloud calls POST /router/telegram/command with the admin bridge token.
// For a sender who is not an admin in a private chat it sends
// "sender_admin": false, so the bridge handles the command as from a user of
// its own bot and withholds agent admin rights. A bridge that knows the field
// echoes it; only then are /research and agent presets allowed for users, as
// the Go bot allows them.
const { default: onMessage } = await loadModule('handlers/message.js');
const { default: onCallback } = await loadModule('handlers/callback_query.js');
const { setupBridge } = await loadModule('lib/bridge.js');

const ADMIN = 7;
const USER = 9;
const GROUP = -1002;
const AGENT_ONLY = /Agent models \(tiiny-agent:\.\.\.\) can only be selected by a bot admin/;
const ADMIN_ONLY = /only for bot admins, in a private chat/;
const PRESETS = { presets: [{ name: 'ops', model: 'tiiny-agent:ops' }] };
let updateId = 900;

// setup fakes a bridge; a new one echoes "sender_admin": false, as the bridge
// with the field does.
function setup({ newBridge }) {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [
    { userId: ADMIN, role: 'admin' },
    { userId: USER, role: 'user' },
  ];
  sdk.state.fetchImpl = async (url, init) => {
    if (url.endsWith('/router/presets')) return sdk.jsonResponse(200, PRESETS);
    const body = init.body ? JSON.parse(init.body) : {};
    const echo = newBridge && body.sender_admin === false ? { sender_admin: false } : {};
    return sdk.jsonResponse(200, { reply: 'ran', ...echo });
  };
}

async function send(text, userId, chatId = userId) {
  updateId += 1;
  const before = sdk.callsOf('sendMessage').length;
  const message = { message_id: 5, from: { id: userId }, chat: { id: chatId }, text };
  await onMessage(message, { update: { update_id: updateId } });
  return sdk.callsOf('sendMessage').slice(before).map((m) => m.text).join('\n');
}

function commandBodies() {
  return sdk.callsOf('fetch')
    .filter((call) => call.url.endsWith('/router/telegram/command'))
    .map((call) => JSON.parse(call.init.body));
}

test('a command from a non-admin is sent with sender_admin false', async () => {
  setup({ newBridge: true });
  await send('/logs', ADMIN);
  await send('/whoami', USER);
  await send('/status@my_bot x', ADMIN, GROUP);
  await send('/new', USER, GROUP);
  assert.deepEqual(commandBodies(), [
    { chat_id: ADMIN, text: '/logs' },
    { chat_id: USER, text: '/whoami', sender_admin: false },
    { chat_id: GROUP, text: '/status x', sender_admin: false },
    { chat_id: GROUP, text: '/new', sender_admin: false },
  ]);
});

test('with a bridge that honours sender_admin, users may run /research and agent presets', async () => {
  setup({ newBridge: true });
  assert.equal(await send('/research topic', USER), 'ran');
  assert.equal(await send('/preset use ops', USER), 'ran');
  assert.equal(await send('/ask /research other', ADMIN, GROUP), 'ran');
  const bodies = commandBodies();
  assert.deepEqual(bodies.filter((b) => b.text !== '/whoami'), [
    { chat_id: USER, text: '/research topic', sender_admin: false },
    { chat_id: USER, text: '/preset use ops', sender_admin: false },
    { chat_id: GROUP, text: '/research other', sender_admin: false },
  ]);
  // The bridge is asked once whether it knows the field, then remembered.
  assert.equal(bodies.filter((b) => b.text === '/whoami').length, 1);
});

test('/model with an agent model stays refused for users, as in the Go bot', async () => {
  setup({ newBridge: true });
  assert.match(await send('/model tiiny-agent:ops', USER), AGENT_ONLY);
  assert.deepEqual(commandBodies(), []);
});

test('with an older bridge that ignores sender_admin, /research and agent presets stay refused', async () => {
  setup({ newBridge: false });
  assert.match(await send('/research topic', USER), ADMIN_ONLY);
  assert.match(await send('/preset use ops', USER), AGENT_ONLY);
  assert.deepEqual(commandBodies().map((b) => b.text), ['/whoami', '/whoami']);
});

test('/setup forgets what the previous bridge supported', async () => {
  setup({ newBridge: true });
  await send('/research topic', USER);
  await setupBridge('https://other.example', 'placeholder', ADMIN);
  await send('/research topic', USER);
  assert.equal(commandBodies().filter((b) => b.text === '/whoami').length, 2);
});

test('menu buttons are sent with the role of the sender', async () => {
  setup({ newBridge: true });
  const press = (userId, chatId, data) => onCallback(
    { id: 'q', from: { id: userId }, message: { chat: { id: chatId } }, data },
    { update: { update_id: ++updateId } },
  );
  await press(USER, USER, 'menu:status');
  await press(ADMIN, ADMIN, 'menu:status');
  assert.deepEqual(commandBodies(), [
    { chat_id: USER, text: '/status', sender_admin: false },
    { chat_id: ADMIN, text: '/status' },
  ]);
  // /running is an admin command on the bridge; the Running button reads the
  // device list directly for everyone, as the Go bot's button does.
  await press(USER, USER, 'menu:running');
  assert.equal(commandBodies().length, 2);
  assert.ok(sdk.callsOf('fetch').some((call) => call.url.endsWith('/api/v1/models/running')));
});
