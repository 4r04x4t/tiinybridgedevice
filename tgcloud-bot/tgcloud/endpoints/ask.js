import { EndpointError } from 'sdk';
import { DEFAULT_MODEL, callBridge, isUserWhitelisted } from '../lib/bridge.js';
import { chatDefaults, recordChatExchange } from '../lib/history.js';

export default async function (params, ctx) {
  if (!(await isUserWhitelisted(ctx?.user?.id))) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  const prompt = (params?.prompt || '').trim();
  if (!prompt) {
    throw new EndpointError('Missing prompt');
  }
  const userId = ctx.user.id;
  const settings = await chatDefaults(userId);
  const model = params?.model || settings?.model || DEFAULT_MODEL;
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

