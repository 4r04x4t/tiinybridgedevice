import { db, fetch } from 'sdk';
import { eq } from 'sdk/db';
import { allowedUsers } from '../schema.js';
import { getBridgeConfig } from './kv_secrets.js';

// Placeholders only (SV1): real URL and token are stored in `kv` via `/setup` in Telegram.
export const BRIDGE_URL = 'https://your-tiiny-bridge-tunnel.example.com';
export const BRIDGE_AUTH_TOKEN = 'CHANGE_ME_BRIDGE_AUTH_TOKEN';
export const DEFAULT_MODEL = '';

// Default-deny whitelist: add your numeric Telegram user ID(s) here (or insert rows into `allowed_users`).
export const ALLOWED_USER_IDS = [];

export async function isUserWhitelisted(userId) {
  if (!userId || typeof userId !== 'number') {
    return false;
  }
  if (ALLOWED_USER_IDS.includes(userId)) {
    return true;
  }
  const rows = await db
    .select()
    .from(allowedUsers)
    .where(eq(allowedUsers.userId, userId))
    .all();
  return rows.length > 0;
}

export async function callBridge(path, method = 'GET', body = null) {
  const cfg = await getBridgeConfig();
  const baseUrl = cfg.url || BRIDGE_URL;
  const token = cfg.token || BRIDGE_AUTH_TOKEN;
  const headers = {
    Authorization: `Bearer ${token}`,
  };
  const init = { method, headers };
  if (body !== null) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  const res = await fetch(`${baseUrl}${path}`, init);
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

