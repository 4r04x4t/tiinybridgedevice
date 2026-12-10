import { db, fetch, kv } from 'sdk';
import { eq } from 'sdk/db';
import { allowedUsers } from '../schema.js';
import { userRole } from './utils.js';
import { getBridgeConfig } from './kv_secrets.js';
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
  const res = await fetch(`${String(cfg.url).replace(/\/+$/, '')}${path}`, init);
  const text = await res.text();
  if (!res.ok) {
    throw new Error(`Bridge HTTP ${res.status}: ${text}`);
  }
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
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
  ]);
}

