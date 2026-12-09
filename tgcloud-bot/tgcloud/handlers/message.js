import { api, db } from 'sdk';
import { chatHistory } from '../schema.js';
import { DEFAULT_MODEL, callBridge, isUserWhitelisted } from '../lib/bridge.js';
import { setBridgeConfig } from '../lib/kv_secrets.js';

async function sendReply(chatId, text) {
  const limit = 4000;
  for (let i = 0; i < text.length || i === 0; i += limit) {
    await api.sendMessage({
      chat_id: chatId,
      text: text.slice(i, i + limit) || '(empty)',
    });
  }
}

export default async function (message) {
  const userId = message.from?.id;
  if (!(await isUserWhitelisted(userId))) {
    return;
  }

  const chatId = message.chat.id;
  const text = (message.text || '').trim();
  if (!text) {
    return;
  }

  try {
    if (text.startsWith('/setup ')) {
      if (message.message_id) {
        try { await api.deleteMessage({ chat_id: chatId, message_id: message.message_id }); } catch {}
      }
      const parts = text.slice(7).trim().split(/\s+/);
      if (parts.length < 2) {
        await sendReply(chatId, 'Usage: /setup <https-bridge-url> <bridge-token> (message deleted automatically)');
        return;
      }
      await setBridgeConfig(parts[0], parts[1], chatId);
      await sendReply(chatId, `Bridge URL saved to kv (${parts[0]}). Token stored securely and message deleted.`);
      return;
    }
    if (text === '/status') {
      const data = await callBridge('/health');
      await sendReply(chatId, JSON.stringify(data, null, 2));
      return;
    }
    if (text === '/usage') {
      const data = await callBridge('/stats');
      await sendReply(chatId, JSON.stringify(data, null, 2));
      return;
    }
    if (text === '/models') {
      const data = await callBridge('/v1/models');
      const ids = (data.data || []).map((m) => `- ${m.id}`).join('\n');
      await sendReply(chatId, ids ? `Models:\n${ids}` : 'No models found.');
      return;
    }
    if (text === '/interrupt') {
      const data = await callBridge('/api/v1/models/interrupt_all', 'POST', {});
      await sendReply(chatId, JSON.stringify(data));
      return;
    }
    if (text === '/donate' || text === '/about') {
      const data = await callBridge('/router/about');
      const lines = [`tiiny-bridge ${data.version || ''}`, `Repo: ${data.repo_url || ''}`, ''];
      for (const d of (data.donate || [])) {
        lines.push(`- ${d.network}: ${d.address}`);
      }
      await sendReply(chatId, lines.join('\n'));
      return;
    }

    const prompt = text.startsWith('/ask ') ? text.slice(5).trim() : text;
    if (prompt.startsWith('/')) {
      const data = await callBridge('/router/telegram/command', 'POST', { chat_id: chatId, text: prompt });
      await sendReply(chatId, data.reply || JSON.stringify(data));
      return;
    }

    const body = {
      model: DEFAULT_MODEL,
      messages: [{ role: 'user', content: prompt }],
      stream: false,
    };
    const resp = await callBridge('/v1/chat/completions', 'POST', body);
    const reply = resp?.choices?.[0]?.message?.content || '(Empty model response)';

    await db.insert(chatHistory).values({
      userId,
      prompt,
      reply,
      createdAt: Math.floor(Date.now() / 1000),
    }).run();

    await sendReply(chatId, reply);
  } catch (err) {
    await sendReply(chatId, `Error: ${err.message}`);
  }
}

