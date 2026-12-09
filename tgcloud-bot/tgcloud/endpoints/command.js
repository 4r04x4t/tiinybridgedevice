import { EndpointError } from 'sdk';
import { callBridge, isUserWhitelisted } from '../lib/bridge.js';
import { parseModelCommand } from '../lib/utils.js';

export default async function (params, ctx) {
  if (!(await isUserWhitelisted(ctx?.user?.id))) {
    throw new EndpointError('Access denied: user not whitelisted');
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
