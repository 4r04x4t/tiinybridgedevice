import { EndpointError } from 'sdk';
import { callBridge, isUserAdmin } from '../lib/bridge.js';

export default async function (params, ctx) {
  // Approving a pending command and loading or unloading models are admin
  // commands on the bridge (they are not in USER_COMMANDS).
  if (!(await isUserAdmin(ctx?.user?.id))) {
    throw new EndpointError('Access denied: admin only');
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
