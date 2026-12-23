import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { sdk, loadModule } from './support/load.mjs';

const { default: onMessage } = await loadModule('handlers/message.js');

const ADMIN = 7;
const USER = 8;

// goList returns the command literals of a list in the Go bot. The bridge runs a
// forwarded command without asking again, so lib/utils.js has to follow these lists.
function goList(file, name) {
  const source = readFileSync(new URL(`../../../go-bridge/${file}`, import.meta.url), 'utf8');
  const list = new RegExp(`${name}\\s*=\\s*(?:map\\[string\\]bool|\\[\\]string)\\{([^}]*)\\}`).exec(source);
  assert.ok(list, `${name} not found in ${file}`);
  const commands = [...list[1].matchAll(/"(\/[^"]+)"/g)].map((match) => match[1]);
  assert.ok(commands.length > 0, `${name} in ${file} has no commands`);
  return commands;
}

async function send(text, userId) {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.allowed_users = [{ userId: ADMIN, role: 'admin' }, { userId: USER, role: 'user' }];
  sdk.state.fetchImpl = async () => sdk.jsonResponse(200, { reply: 'ran', sender_admin: false });
  const message = { message_id: 1, from: { id: userId }, chat: { id: userId, type: 'private' }, text };
  await onMessage(message, { update: { update_id: 1 } });
  return {
    forwarded: sdk.callsOf('fetch').length > 0,
    asked: sdk.callsOf('sendMessage').some((m) => m.reply_markup),
    reply: sdk.callsOf('sendMessage').map((m) => m.text).join('\n'),
  };
}

test('every command the Go bot confirms asks for confirmation here too', async () => {
  const commands = [
    ...goList('telegram_ext.go', 'tgConfirmCommands'),
    ...goList('telegram_ext.go', 'tgConfirmPrefixes').map((prefix) => `${prefix}item-1`),
  ];
  const unconfirmed = [];
  for (const command of commands) {
    const { forwarded, asked } = await send(command, ADMIN);
    if (forwarded || !asked) unconfirmed.push(command);
  }
  assert.deepEqual(unconfirmed, []);
});

test('a user may run every user command of the Go bot', async () => {
  const refused = [];
  for (const command of goList('telegram_admin.go', 'tgUserCommands')) {
    const { reply } = await send(`${command} x`, USER);
    if (reply.includes('only for bot admins')) refused.push(command);
  }
  assert.deepEqual(refused, []);
});
