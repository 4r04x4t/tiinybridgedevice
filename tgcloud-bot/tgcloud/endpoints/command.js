import { EndpointError } from 'sdk';
import { callBridge, isUserAdmin } from '../lib/bridge.js';
import { parseModelCommand } from '../lib/utils.js';

export default async function (params, ctx) {
  // Approving a pending command and loading or unloading models are admin
  // commands on the bridge (they are not in USER_COMMANDS).
  if (!(await isUserAdmin(ctx?.user?.id))) {
    throw new EndpointError('Access denied: admin only');
  }
  const command = parseModelCommand(params?.command);
  if (!command) {
    throw new EndpointError('Only /load and /unload commands are allowed');
  }
  return await callBridge('/router/telegram/command', 'POST', {
    chat_id: ctx?.user?.id,
    text: command,
  });
}
