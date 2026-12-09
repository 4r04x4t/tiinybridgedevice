import { api, kv, fetch } from 'sdk';
import { getBridgeConfig } from '../lib/kv_secrets.js';

export default async function () {
  const { url, token, adminChatId } = await getBridgeConfig();
  if (!url) return { skipped: 'bridge_url not configured in kv' };

  const prevState = (await kv.get('health_state')) || 'up';
  let ok = false;
  let detail = '';
  try {
    const headers = token ? { Authorization: `Bearer ${token}` } : {};
    const resp = await fetch(`${url.replace(/\/+$/, '')}/health`, { headers });
    ok = resp.ok;
    if (!ok) detail = `HTTP ${resp.status}`;
  } catch (err) {
    ok = false;
    detail = err?.message || 'unreachable';
  }

  const failCount = ok ? 0 : ((await kv.get('health_fails')) || 0) + 1;
  await kv.set('health_fails', failCount);

  if (!ok && failCount >= 3 && prevState !== 'down') {
    await kv.set('health_state', 'down');
    if (adminChatId) {
      await api.sendMessage({
        chat_id: adminChatId,
        text: `ALERT: tiiny-bridge unreachable for ${failCount} checks (${detail}).`,
      });
    }
  } else if (ok && prevState === 'down') {
    await kv.set('health_state', 'up');
    if (adminChatId) {
      await api.sendMessage({
        chat_id: adminChatId,
        text: 'RECOVERY: tiiny-bridge is back online.',
      });
    }
  }
  return { ok, failCount };
}
