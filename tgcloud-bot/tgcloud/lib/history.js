import { db } from 'sdk';
import { and, desc, eq, lte } from 'sdk/db';
import { chatHistory, chatSettings, usageLog } from '../schema.js';

const HISTORY_LIMIT = 100;

export async function chatDefaults(userId) {
  const rows = await db
    .select()
    .from(chatSettings)
    .where(eq(chatSettings.chatId, userId))
    .limit(1)
    .all();
  return rows[0] || null;
}

export async function recordChatExchange(userId, chatId, model, prompt, reply, usage) {
  const now = Math.floor(Date.now() / 1000);
  await db.insert(chatHistory).values({
    userId,
    chatId,
    prompt,
    reply,
    createdAt: now,
  }).run();
  await db.insert(usageLog).values({
    userId,
    chatId,
    model,
    promptTokens: Number(usage?.prompt_tokens || 0),
    completionTokens: Number(usage?.completion_tokens || 0),
    totalTokens: Number(usage?.total_tokens || 0),
    createdAt: now,
  }).run();
  await pruneChatHistory(chatId);
}

export async function pruneChatHistory(chatId) {
  const rows = await db
    .select({ id: chatHistory.id })
    .from(chatHistory)
    .where(eq(chatHistory.chatId, chatId))
    .orderBy(desc(chatHistory.id))
    .limit(HISTORY_LIMIT + 1)
    .all();
  if (rows.length > HISTORY_LIMIT) {
    await db.delete(chatHistory)
      .where(and(
        eq(chatHistory.chatId, chatId),
        lte(chatHistory.id, rows[HISTORY_LIMIT].id),
      ))
      .run();
  }
}
