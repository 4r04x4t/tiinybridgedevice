import { api } from 'sdk';
import { callBridge } from '../lib/bridge.js';

export default async function (cq) {
  await api.answerCallbackQuery({ callback_query_id: cq.id, text: 'OK' });
  const chatId = cq.message?.chat?.id;
  if (!chatId || !cq.data) return;
  const res = await callBridge('/router/telegram/command', 'POST', { chat_id: chatId, text: cq.data });
  if (res?.reply) {
    await api.sendMessage({ chat_id: chatId, text: res.reply });
  }
}

