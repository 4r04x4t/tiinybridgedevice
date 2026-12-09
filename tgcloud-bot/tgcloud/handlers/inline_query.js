import { api } from 'sdk';
import { callBridge } from '../lib/bridge.js';

export default async function (iq) {
  const q = (iq.query || '').trim();
  if (!q) return;
  const res = await callBridge('/router/telegram/command', 'POST', { chat_id: iq.from?.id || 0, text: '/ask ' + q });
  const answer = (res?.reply || 'No response').slice(0, 3500);
  await api.answerInlineQuery({
    inline_query_id: iq.id,
    results: [{
      type: 'article',
      id: '1',
      title: 'Tiiny Bridge Answer',
      input_message_content: { message_text: answer },
    }],
    cache_time: 5,
  });
}

