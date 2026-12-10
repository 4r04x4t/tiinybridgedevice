import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

const { default: onMessage } = await loadModule('handlers/message.js');

const ADMIN = 7;
const USER = 8;
const GROUP = -1001;
const DELETED = /was deleted from this chat/;
const NOT_DELETED = /Could not delete your message/;
let updateId = 200;

function setup(deleteResult) {
  sdk.resetSdk();
  sdk.state.tables.allowed_users = [
    { userId: ADMIN, role: 'admin' },
    { userId: USER, role: 'user' },
  ];
  sdk.state.apiImpl.deleteMessage = async () => {
    if (deleteResult instanceof Error) throw deleteResult;
    return deleteResult;
  };
}

async function send(text, userId, chatId = userId) {
  updateId += 1;
  const message = { message_id: 42, from: { id: userId }, chat: { id: chatId }, text };
  await onMessage(message, { update: { update_id: updateId } });
  const replies = sdk.callsOf('sendMessage').map((m) => m.text).join('\n');
  return replies;
}

test('/setup says the token message was deleted only when Telegram confirmed it', async () => {
  setup(true);
  let reply = await send('/setup https://bridge.example placeholder', ADMIN);
  assert.match(reply, DELETED);
  assert.equal(sdk.state.kv.get('bridge_url'), 'https://bridge.example');

  setup(new Error('Bad Request: message can\'t be deleted'));
  reply = await send('/setup https://bridge.example placeholder', ADMIN);
  assert.doesNotMatch(reply, DELETED);
  assert.match(reply, NOT_DELETED);
  assert.match(reply, /rotate the bridge token/);
  assert.equal(sdk.state.kv.get('bridge_url'), 'https://bridge.example');

  setup(false);
  reply = await send('/setup https://bridge.example placeholder', ADMIN);
  assert.match(reply, NOT_DELETED);
});

test('/setup with a bad URL still reports what happened to the token message', async () => {
  setup(true);
  const reply = await send('/setup http://bridge.example placeholder', ADMIN);
  assert.match(reply, /must be HTTPS/);
  assert.match(reply, DELETED);
  assert.equal(sdk.state.kv.has('bridge_url'), false);
});

test('a refused command that carries a secret is deleted and the outcome reported', async () => {
  setup(true);
  let reply = await send('/setup https://other.example placeholder', USER);
  assert.match(reply, /only for bot admins/);
  assert.match(reply, DELETED);
  assert.equal(sdk.callsOf('deleteMessage').length, 1);

  setup(new Error('not enough rights'));
  reply = await send('/login placeholder', ADMIN, GROUP);
  assert.match(reply, /only for bot admins/);
  assert.match(reply, NOT_DELETED);
  assert.equal(sdk.state.kv.has('bridge_url'), false);
});
