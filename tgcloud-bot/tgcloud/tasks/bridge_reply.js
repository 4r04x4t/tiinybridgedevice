import { api, db, tasks } from 'sdk';
import { eq } from 'sdk/db';
import { pendingRequests } from '../schema.js';
import { callBridge, chatDefaultModel } from '../lib/bridge.js';

const RETRY_DELAYS = [30, 120, 600, 3600];

export default async function ({ requestId }) {
  const rows = await db.select().from(pendingRequests).where(eq(pendingRequests.id, requestId)).all();
  const pending = rows[0];
  if (!pending || pending.status === 'done' || pending.status === 'failed') {
    return;
  }
  try {
    await callBridge('/v1/chat/completions', 'POST', {
      model: chatDefaultModel(),
      messages: [{ role: 'user', content: pending.prompt }],
      stream: false,
    }, {
      'X-Tiiny-Telegram-Chat-ID': String(pending.chatId),
    });
    await db.delete(pendingRequests).where(eq(pendingRequests.id, requestId)).run();
  } catch (error) {
    await retryOrFail(pending, error);
  }
}

async function retryOrFail(pending, error) {
  const attempts = pending.attempts + 1;
  const now = Math.floor(Date.now() / 1000);
  if (attempts > RETRY_DELAYS.length) {
    await db.update(pendingRequests).set({
      attempts,
      status: 'failed',
      lastError: error.message,
      updatedAt: now,
    }).where(eq(pendingRequests.id, pending.id)).run();
    await api.sendMessage({
      chat_id: pending.chatId,
      text: `Tiiny is still unavailable after ${RETRY_DELAYS.length} attempts. Please retry later.`,
    });
    return;
  }
  await db.update(pendingRequests).set({
    attempts,
    status: 'queued',
    lastError: error.message,
    updatedAt: now,
  }).where(eq(pendingRequests.id, pending.id)).run();
  if (attempts === 1) {
    await api.sendMessage({
      chat_id: pending.chatId,
      text: 'Tiiny is offline; your request is queued and will be retried automatically.',
    });
  }
  await tasks.enqueue('bridge_reply', { requestId: pending.id }, {
    delay: RETRY_DELAYS[attempts - 1],
  });
}
