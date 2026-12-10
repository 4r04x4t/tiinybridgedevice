import test from 'node:test';
import assert from 'node:assert/strict';
import { sdk, loadModule } from './support/load.mjs';

const { isDangerousCommand, normalizeCommand } = await loadModule('lib/utils.js');
const { default: onMessage } = await loadModule('handlers/message.js');

const ADMIN = 7;

function message(text, userId = ADMIN, chatId = userId) {
  return { message_id: 1, from: { id: userId }, chat: { id: chatId, type: 'private' }, text };
}

function setup() {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [{ userId: ADMIN, role: 'admin' }];
  sdk.state.fetchImpl = async () => sdk.jsonResponse(200, { reply: 'ran' });
}

test('dangerous commands are found in every spelling the bridge accepts', () => {
  for (const text of [
    '/restart', '/Restart', '/RESTART', '/restart@MyBot', '/Restart@My_Bot',
    '  /tiiny_reboot  ', '/TIINY_REBOOT', '/tiiny_shutdown@bot', '/power   off',
    '/Power off', '/power\toff', '/unload_all@bot', '/router_wifi  off',
    '/hf_del llama3', '/HF_DEL@bot llama3', '/hf_del   llama3',
    '/TİİNY_REBOOT', '/power\u0085off',
  ]) {
    assert.equal(isDangerousCommand(text), true, JSON.stringify(text));
  }
  for (const text of ['/status', '/hf_del', '/power', '/power on', '/router_wifi on', '/restarts', 'restart']) {
    assert.equal(isDangerousCommand(text), false, JSON.stringify(text));
  }
});

test('commands are normalised like the bridge dispatcher does', () => {
  assert.equal(normalizeCommand('  /Load@my_bot Model-A  '), '/load Model-A');
  assert.equal(normalizeCommand('/SET system_prompt Keep  Case'), '/set system_prompt Keep  Case');
  assert.equal(normalizeCommand('hello World'), 'hello World');
});

test('a dangerous command with a bot suffix asks for confirmation and is not forwarded', async () => {
  setup();
  await onMessage(message('/Restart@MyBot'), { update: { update_id: 1 } });
  assert.equal(sdk.callsOf('fetch').length, 0);
  const prompt = sdk.callsOf('sendMessage').find((m) => m.reply_markup);
  assert.ok(prompt, 'no confirmation prompt was sent');
  const pending = [...sdk.state.kv.entries()].find(([key]) => key.startsWith('approval:'));
  assert.equal(JSON.parse(pending[1]).command, '/restart');
});

test('/hf_del asks for confirmation', async () => {
  setup();
  await onMessage(message('/hf_del big-model'), { update: { update_id: 2 } });
  assert.equal(sdk.callsOf('fetch').length, 0);
  assert.ok(sdk.callsOf('sendMessage').some((m) => m.reply_markup));
});

test('a harmless command is forwarded in canonical form', async () => {
  setup();
  await onMessage(message('/Running@MyBot'), { update: { update_id: 3 } });
  const [call] = sdk.callsOf('fetch');
  assert.equal(JSON.parse(call.init.body).text, '/running');
});
