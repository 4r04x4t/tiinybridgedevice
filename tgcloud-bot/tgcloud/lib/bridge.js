import { db, fetch, kv } from 'sdk';
import { eq } from 'sdk/db';
import { allowedUsers } from '../schema.js';
import { isUserAllowed } from './utils.js';

export const DEFAULT_MODEL = '';

// Default-deny whitelist: add your numeric Telegram user ID(s) here (or insert rows into `allowed_users`).
export const ALLOWED_USER_IDS = [];

export async function isUserWhitelisted(userId) {
  if (!Number.isInteger(userId)) return false;
  if (ALLOWED_USER_IDS.includes(userId)) return true;
  const rows = await db
    .select()
    .from(allowedUsers)
    .where(eq(allowedUsers.userId, userId))
    .all();
  return isUserAllowed(userId, ALLOWED_USER_IDS, rows);
}

export async function callBridge(path, method = 'GET', body = null, extraHeaders = {}) {
  const [url, token] = await Promise.all([
    kv.get('bridge_url'),
    kv.get('bridge_auth_token'),
  ]);
  if (!url || !token) {
    throw new Error('Bridge is not configured; run /setup <https-url> <token>.');
  }
  const headers = {
    Authorization: `Bearer ${token}`,
    ...extraHeaders,
  };
  const init = { method, headers };
  if (body !== null) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }

  const res = await fetch(`${String(url).replace(/\/+$/, '')}${path}`, init);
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

export async function setupBridge(rawURL, token) {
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
    kv.set('bridge_auth_token', token.trim()),
  ]);
}

