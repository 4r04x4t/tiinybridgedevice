import { api } from 'sdk';
import { callBridge, getUserRole, isDuplicateUpdate, setupBridge } from '../lib/bridge.js';
import { enqueueInference } from '../lib/queue.js';
import {
  ADMIN_ONLY_TEXT,
  adminAllowed,
  commandWord,
  confirmationCommand,
  isAdminRequest,
  isDangerousCommand,
  normalizeCommand,
  splitMessage,
} from '../lib/utils.js';
import { requestServerlessApproval } from '../lib/approval.js';

async function sendReply(chatId, text) {
  for (const chunk of splitMessage(text)) {
    await api.sendMessage({
      chat_id: chatId,
      text: chunk,
    });
  }
}

export default async function (message, ctx) {
  const userId = message.from?.id;
  const role = await getUserRole(userId);
  if (!role) {
    return;
  }
  if (await isDuplicateUpdate(ctx?.update?.update_id)) {
    return;
  }

  const chatId = message.chat.id;
  // The same canonical form as the bridge dispatcher, so "/Status@my_bot" is
  // "/status" here too and no spelling slips past the checks below.
  const text = normalizeCommand(message.text);
  if (!text) {
    return;
  }

  try {
    // Like the Go bot: admin commands (and /setup, which repoints the bot at
    // another bridge) only for admins, in their private chat with the bot.
    if (isAdminRequest(text) && !adminAllowed(role, userId, chatId)) {
      await sendReply(chatId, ADMIN_ONLY_TEXT);
      return;
    }
    if (commandWord(text) === '/setup') {
      const fields = text.split(/\s+/);
      if (fields.length !== 3) {
        await sendReply(chatId, 'Usage: /setup <https-url> <token>');
        return;
      }
      if (message.message_id) {
        try { await api.deleteMessage({ chat_id: chatId, message_id: message.message_id }); } catch {}
      }
      await setupBridge(fields[1], fields[2], chatId);
      await sendReply(chatId, 'Bridge URL and token saved securely; setup message deleted.');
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

    const prompt = text.startsWith('/ask ') ? normalizeCommand(text.slice(5)) : text;
    if (prompt.startsWith('/')) {
      if (isDangerousCommand(prompt)) {
        await requestServerlessApproval(chatId, confirmationCommand(prompt));
        return;
      }
      const data = await callBridge('/router/telegram/command', 'POST', { chat_id: chatId, text: prompt });
      await sendReply(chatId, data.reply || JSON.stringify(data));
      return;
    }

    await enqueueInference(userId, chatId, prompt);
    await sendReply(chatId, 'Request queued; Tiiny Bridge will answer here when it is ready.');
  } catch (err) {
    await sendReply(chatId, `Error: ${err.message}`);
  }
}

