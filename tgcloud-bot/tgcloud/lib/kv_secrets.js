import { kv } from 'sdk';

export async function getBridgeConfig() {
  const url = await kv.get('bridge_url');
  const token = await kv.get('bridge_token');
  const adminChatId = await kv.get('admin_chat_id');
  return { url: url || '', token: token || '', adminChatId: adminChatId || null };
}

export async function setBridgeConfig(url, token, adminChatId) {
  if (url) await kv.set('bridge_url', url.replace(/\/+$/, ''));
  if (token) await kv.set('bridge_token', token);
  if (adminChatId) await kv.set('admin_chat_id', adminChatId);
}
