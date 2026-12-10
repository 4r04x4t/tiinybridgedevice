import { EndpointError } from 'sdk';
import { callBridge, chatDefaultModel, getUserRole } from '../lib/bridge.js';
import { chatDefaults, recordChatExchange } from '../lib/history.js';
import { isAgentModel } from '../lib/utils.js';

export default async function (params, ctx) {
  const role = await getUserRole(ctx?.user?.id);
  if (!role) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  const prompt = (params?.prompt || '').trim();
  if (!prompt) {
    throw new EndpointError('Missing prompt');
  }
  const userId = ctx.user.id;
  const settings = await chatDefaults(userId);
  const model = params?.model || settings?.model || chatDefaultModel();
  // The bridge sees the admin token, so an agent model would run as admin.
  if (isAgentModel(model) && role !== 'admin') {
    throw new EndpointError('Access denied: agent models (tiiny-agent:...) are for bot admins only');
  }
  const messages = [];
  if (settings?.systemPrompt) {
    messages.push({ role: 'system', content: settings.systemPrompt });
  }
  messages.push({ role: 'user', content: prompt });
  const resp = await callBridge('/v1/chat/completions', 'POST', {
    model,
    messages,
    stream: false,
  });
  const reply = resp?.choices?.[0]?.message?.content || '';
  await recordChatExchange(userId, userId, model, prompt, reply, resp?.usage);
  return {
    reply,
    usage: resp?.usage || null,
  };
}

