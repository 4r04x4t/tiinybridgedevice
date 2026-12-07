import { EndpointError } from 'sdk';
import { DEFAULT_MODEL, callBridge, isUserWhitelisted } from '../lib/bridge.js';

export default async function (params, ctx) {
  if (!(await isUserWhitelisted(ctx?.user?.id))) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  const prompt = (params?.prompt || '').trim();
  if (!prompt) {
    throw new EndpointError('Missing prompt');
  }
  const resp = await callBridge('/v1/chat/completions', 'POST', {
    model: params?.model || DEFAULT_MODEL,
    messages: [{ role: 'user', content: prompt }],
    stream: false,
  });
  return {
    reply: resp?.choices?.[0]?.message?.content || '',
    usage: resp?.usage || null,
  };
}

