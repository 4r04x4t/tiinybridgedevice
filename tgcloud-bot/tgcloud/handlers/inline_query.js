import { api } from 'sdk';
import { callBridge, isDuplicateUpdate, isUserWhitelisted } from '../lib/bridge.js';
import { DEFAULT_MODEL } from '../lib/bridge.js';
import { splitMessage } from '../lib/utils.js';

export default async function (query, ctx) {
  const userId = query.from?.id;
  if (!(await isUserWhitelisted(userId))) {
    await answer(query.id, []);
    return;
  }
  if (await isDuplicateUpdate(ctx?.update?.update_id)) return;
  const prompt = String(query.query || '').trim().slice(0, 512);
  if (!prompt) {
    await answer(query.id, []);
    return;
  }
  try {
    const response = await callBridge('/v1/chat/completions', 'POST', {
      model: DEFAULT_MODEL,
      messages: [{ role: 'user', content: prompt }],
      stream: false,
    });
    const reply = splitMessage(response?.choices?.[0]?.message?.content || '(empty)', 3900)[0];
    await answer(query.id, [{
      type: 'article',
      id: `tiiny-${query.id}`,
      title: 'Tiiny answer',
      input_message_content: { message_text: reply },
    }]);
  } catch (error) {
    // An inline result is posted into a chat the user picks, which may have
    // members who are not allowed: no bridge details there, only in the log.
    console.error(`inline query: ${error?.message || error}`);
    await answer(query.id, [{
      type: 'article',
      id: `error-${query.id}`,
      title: 'Tiiny unavailable',
      input_message_content: { message_text: 'Tiiny is unavailable right now. Try again later.' },
    }]);
  }
}

async function answer(inlineQueryID, results) {
  await api.answerInlineQuery({
    inline_query_id: inlineQueryID,
    results,
    cache_time: 15,
    is_personal: true,
  });
}
