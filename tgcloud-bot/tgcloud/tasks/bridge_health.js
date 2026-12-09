import { api, kv, fetch } from 'sdk';
import { getBridgeConfig } from '../lib/kv_secrets.js';

export default async function () {
  const { url } = await getBridgeConfig();
  if (!url) return { skipped: 'bridge_url not configured in kv' };

  const prevState = (await kv.get('health_state')) || 'up';
  let ok = false;
  try {
    const resp = await fetch(`${url.replace(/\/+$/, '')}/health`);
    ok = resp.ok;
  } catch {
    ok = false;
  }

  const failCount = ok ? 0 : ((await kv.get('health_fails')) || 0) + 1;
  await kv.set('health_fails', failCount);
  if (!ok && failCount >= 3 && prevState !== 'down') {
    await kv.set('health_state', 'down');
  } else if (ok && prevState === 'down') {
    await kv.set('health_state', 'up');
  }
  return { ok, failCount, apiReady: typeof api === 'object' };
}

