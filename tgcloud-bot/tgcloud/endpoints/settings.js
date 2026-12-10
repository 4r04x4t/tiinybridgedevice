import { EndpointError, db } from 'sdk';
import { eq } from 'sdk/db';
import { chatSettings } from '../schema.js';
import { getUserRole } from '../lib/bridge.js';
import { isAgentModel } from '../lib/utils.js';

export default async function (params, ctx) {
  const userId = ctx?.user?.id;
  const role = await getUserRole(userId);
  if (!role) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  // The saved model feeds the ask endpoint, which sends the admin token.
  if (isAgentModel(params?.model) && role !== 'admin') {
    throw new EndpointError('Access denied: agent models (tiiny-agent:...) are for bot admins only');
  }
  if (!params?.model && !params?.preset && !params?.language && params?.systemPrompt === undefined && params?.voiceMode === undefined) {
    const rows = await db.select().from(chatSettings).where(eq(chatSettings.chatId, userId)).all();
    return rows[0] || null;
  }
  const now = Math.floor(Date.now() / 1000);
  await db.insert(chatSettings).values({
    chatId: userId,
    userId,
    model: String(params.model || '').trim(),
    preset: String(params.preset || '').trim(),
    systemPrompt: String(params.systemPrompt || '').slice(0, 8000),
    language: String(params.language || 'en').trim().slice(0, 16),
    voiceMode: params.voiceMode ? 1 : 0,
    updatedAt: now,
  }).onConflictDoUpdate({
    target: chatSettings.chatId,
    set: {
      model: String(params.model || '').trim(),
      preset: String(params.preset || '').trim(),
      systemPrompt: String(params.systemPrompt || '').slice(0, 8000),
      language: String(params.language || 'en').trim().slice(0, 16),
      voiceMode: params.voiceMode ? 1 : 0,
      updatedAt: now,
    },
  }).run();
  return { ok: true };
}
