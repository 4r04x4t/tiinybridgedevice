import { api, kv } from 'sdk';

export async function requestServerlessApproval(chatId, command) {
  const id = crypto.randomUUID().replaceAll('-', '').slice(0, 16);
  await kv.set(`approval:${id}`, JSON.stringify({
    chatId,
    command,
    expiresAt: Date.now() + 2 * 60 * 1000,
  }), { ttl: 120 });
  await api.sendMessage({
    chat_id: chatId,
    text: `Confirm dangerous action: ${command}`,
    reply_markup: {
      inline_keyboard: [[
        { text: 'Approve', callback_data: `s4a:${id}` },
        { text: 'Reject', callback_data: `s4r:${id}` },
      ]],
    },
  });
}

export async function takeServerlessApproval(id) {
  const key = `approval:${id}`;
  const raw = await kv.get(key);
  if (!raw) return null;
  await kv.delete(key);
  try {
    const pending = JSON.parse(raw);
    if (pending.expiresAt < Date.now()) return null;
    return pending;
  } catch {
    return null;
  }
}
