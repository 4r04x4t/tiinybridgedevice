import { db, fetch } from 'sdk';
import { eq } from 'sdk/db';
import { allowedUsers } from '../schema.js';

// Fill these in before running `npx tgcloud push`:
// BRIDGE_URL must be an HTTPS tunnel URL pointing to tiiny-bridge (e.g. Cloudflare Tunnel or Tailscale Funnel).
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
  const headers = {
    Authorization: `Bearer ${BRIDGE_AUTH_TOKEN}`,
  };
  const init = { method, headers };
  if (body !== null) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  const res = await fetch(`${BRIDGE_URL}${path}`, init);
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

