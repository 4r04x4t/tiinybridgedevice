import { db, fetch, kv } from 'sdk';
import { eq } from 'sdk/db';
import { allowedUsers } from '../schema.js';
import { bridgeErrorMessage, isAgentModel, userRole } from './utils.js';
import { getBridgeConfig } from './kv_secrets.js';
// DEFAULT_MODEL is the model of every user's plain chat, inline query and Mini
// App ask without a saved model. Read it through chatDefaultModel only.
export const DEFAULT_MODEL = '';

// Default-deny whitelist: add your numeric Telegram user ID(s) here (or insert rows into `allowed_users`).
// The IDs listed here are admins. A row in `allowed_users` is an admin only with role 'admin';
// with the default role 'user' it may run only the user commands (see USER_COMMANDS in utils.js).
export const ALLOWED_USER_IDS = [];

// getUserRole returns 'admin', 'user', or null for a user who is not allowed.
export async function getUserRole(userId) {
  if (!Number.isInteger(userId)) return null;
  if (ALLOWED_USER_IDS.includes(userId)) return 'admin';
  const rows = await db
    .select()
    .from(allowedUsers)
    .where(eq(allowedUsers.userId, userId))
    .all();
  return userRole(userId, ALLOWED_USER_IDS, rows);
}

export async function isUserWhitelisted(userId) {
  return (await getUserRole(userId)) !== null;
}

export async function isUserAdmin(userId) {
  return (await getUserRole(userId)) === 'admin';
}

// chatDefaultModel returns the configured default model, or '' (the bridge's
// own default) when it is an agent model. Every request goes with the admin
// bridge token, so an agent model as the default would run an agent with admin
// rights for every user; it is dropped with a clear log line instead.
export function chatDefaultModel(configured = DEFAULT_MODEL) {
  if (!isAgentModel(configured)) return configured;
  console.error(`DEFAULT_MODEL "${configured}" is an agent model, which would run as admin for every user; using no default model. Set DEFAULT_MODEL in tgcloud/lib/bridge.js to an ordinary model.`);
  return '';
}

const MAX_ERROR_BODY_BYTES = 64 * 1024;
const LOG_ERROR_BODY_UNITS = 2000;

// readErrorBody reads at most MAX_ERROR_BODY_BYTES of an error reply: only a
// short message is shown, so a huge upstream dump is not read in full.
async function readErrorBody(res) {
  const reader = res.body?.getReader?.();
  if (!reader || typeof TextDecoder !== 'function') {
    return (await res.text()).slice(0, MAX_ERROR_BODY_BYTES);
  }
  const decoder = new TextDecoder();
  let text = '';
  let size = 0;
  while (size < MAX_ERROR_BODY_BYTES) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.length;
    text += decoder.decode(value, { stream: true });
  }
  reader.cancel().catch(() => {});
  return text.slice(0, MAX_ERROR_BODY_BYTES);
}

export async function callBridge(path, method = 'GET', body = null, extraHeaders = {}) {
  const cfg = await getBridgeConfig();
  if (!cfg.url || !cfg.token) {
    throw new Error('Bridge is not configured; run /setup <https-url> <token>.');
  }
  const headers = {
    Authorization: `Bearer ${cfg.token}`,
    ...extraHeaders,
  };
  const init = { method, headers };
  if (body !== null) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(`${String(cfg.url).replace(/\/+$/, '')}${path}`, init);
  } catch (error) {
    // The runtime's text can name the private tunnel address; it goes to the log only.
    console.error(`bridge ${method} ${path}: ${error?.message || error}`);
    throw new Error('Bridge unreachable; try again later.');
  }
  if (!res.ok) {
    const errorBody = await readErrorBody(res);
    console.error(`bridge ${method} ${path}: HTTP ${res.status}: ${errorBody.slice(0, LOG_ERROR_BODY_UNITS)}`);
    throw new Error(bridgeErrorMessage(res.status, errorBody));
  }
  const text = await res.text();
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

// callBridgeCommand runs a bot command through POST /router/telegram/command.
// With senderAdmin false the bridge handles it as from a sender without admin
// rights, as its own bot does: admin commands are refused and agent runs get no
// admin privilege. The field can only lower privilege, so an admin sends none.
export async function callBridgeCommand(chatId, text, senderAdmin) {
  const body = { chat_id: chatId, text };
  if (!senderAdmin) body.sender_admin = false;
  return callBridge('/router/telegram/command', 'POST', body);
}

const SENDER_ADMIN_KEY = 'bridge_sender_admin';

// bridgeLowersPrivilege reports whether the bridge honours "sender_admin":
// false. An older bridge ignores the field and would run an agent as admin, so
// it is asked first with the harmless /whoami (a bridge that knows the field
// echoes it). A yes is remembered for an hour; a no is not, so an upgraded
// bridge is seen at once.
export async function bridgeLowersPrivilege(chatId) {
  if (await kv.get(SENDER_ADMIN_KEY)) return true;
  const data = await callBridgeCommand(chatId, '/whoami', false);
  if (data?.sender_admin !== false) return false;
  await kv.set(SENDER_ADMIN_KEY, 1, { ttl: 3600 });
  return true;
}

export async function isDuplicateUpdate(updateID) {
  if (!updateID) {
    return false;
  }
  const key = `upd:${updateID}`;
  try {
    return (await kv.add(key, 1, { ttl: 86400 })) === false;
  } catch (error) {
    if (await kv.get(key)) {
      return true;
    }
    throw error;
  }
}

export async function setupBridge(rawURL, token, adminChatId = null) {
  let parsed;
  try {
    parsed = new URL(rawURL);
  } catch {
    throw new Error('Invalid bridge URL.');
  }
  if (parsed.protocol !== 'https:' || parsed.username || parsed.password) {
    throw new Error('Bridge URL must be HTTPS and must not contain credentials.');
  }
  if (!token.trim()) {
    throw new Error('Bridge token is required.');
  }
  await Promise.all([
    kv.set('bridge_url', parsed.toString().replace(/\/+$/, '')),
    kv.set('bridge_token', token.trim()),
    adminChatId === null ? Promise.resolve() : kv.set('admin_chat_id', adminChatId),
    // Another bridge may not know "sender_admin": ask it again.
    kv.delete(SENDER_ADMIN_KEY),
  ]);
}

