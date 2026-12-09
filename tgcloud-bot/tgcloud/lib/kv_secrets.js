import { kv } from 'sdk';

export async function getBridgeConfig() {
  const url = await kv.get('bridge_url');
  const token = await kv.get('bridge_token');
  return { url: url || '', token: token || '' };
}

export async function setBridgeConfig(url, token) {
  if (url) await kv.set('bridge_url', url);
  if (token) await kv.set('bridge_token', token);
}

