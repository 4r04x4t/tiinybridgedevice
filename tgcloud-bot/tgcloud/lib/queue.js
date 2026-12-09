import { db, tasks } from 'sdk';
import { pendingRequests } from '../schema.js';

export async function enqueueInference(userId, chatId, prompt) {
  const now = Math.floor(Date.now() / 1000);
  const id = crypto.randomUUID();
  await db.insert(pendingRequests).values({
    id,
    userId,
    chatId,
    prompt,
    attempts: 0,
    status: 'queued',
    lastError: '',
    createdAt: now,
    updatedAt: now,
  }).run();
  await tasks.enqueue('bridge_reply', { requestId: id });
  return id;
}
