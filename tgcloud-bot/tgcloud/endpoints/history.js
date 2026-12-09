import { EndpointError, db } from 'sdk';
import { desc, eq } from 'sdk/db';
import { chatHistory } from '../schema.js';
import { isUserWhitelisted } from '../lib/bridge.js';

export default async function (_params, ctx) {
  const userId = ctx?.user?.id;
  if (!(await isUserWhitelisted(userId))) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  const rows = await db
    .select()
    .from(chatHistory)
    .where(eq(chatHistory.chatId, userId))
    .orderBy(desc(chatHistory.id))
    .limit(50)
    .all();
  return { history: rows.reverse() };
}
