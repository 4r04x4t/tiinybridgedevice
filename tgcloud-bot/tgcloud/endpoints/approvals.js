import { EndpointError } from 'sdk';
import { callBridge, isUserWhitelisted } from '../lib/bridge.js';

export default async function (params, ctx) {
  if (!(await isUserWhitelisted(ctx?.user?.id))) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  if (!params?.id) {
    return await callBridge('/router/telegram/approvals');
  }
  const action = String(params.action || '').trim().toLowerCase();
  if (action !== 'approve' && action !== 'reject') {
    throw new EndpointError('Invalid approval action');
  }
  return await callBridge(
    `/router/telegram/approvals/${encodeURIComponent(params.id)}`,
    'POST',
    { action },
  );
}
