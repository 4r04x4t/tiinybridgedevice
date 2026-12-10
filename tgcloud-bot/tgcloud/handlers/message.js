import { api } from 'sdk';
import {
  bridgeLowersPrivilege,
  callBridge,
  callBridgeCommand,
  getUserRole,
  isDuplicateUpdate,
  setupBridge,
} from '../lib/bridge.js';
import { enqueueInference } from '../lib/queue.js';
import {
  ADMIN_ONLY_TEXT,
  AGENT_MODEL_ADMIN_ONLY_TEXT,
  adminAllowed,
  commandWord,
  confirmationCommand,
  isAdminRequest,
  isAgentModel,
  isDangerousCommand,
  modelCommandArgument,
  normalizeCommand,
  presetUseName,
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

// Commands whose message carries a password or a token: Go tgSecretCommands,
// plus /setup with the bridge token.
const SECRET_COMMANDS = new Set(['/setup', '/login', '/dyndns', '/wifi_connect']);
const SECRET_DELETED = 'Your message with the secret was deleted from this chat.';
const SECRET_NOT_DELETED = 'Could not delete your message with the secret. Delete it from this chat yourself.';
const ROTATE_TOKEN = 'If others can read this chat, rotate the bridge token.';

// deleteSecretMessage deletes a message that carried a secret and returns a
// note for the sender. Like Go tgSecretNote it never claims a deletion that
// Telegram refused: a bot cannot delete in a group unless it is an admin there.
async function deleteSecretMessage(message) {
  if (!message.message_id) return SECRET_NOT_DELETED;
  try {
    const result = await api.deleteMessage({ chat_id: message.chat.id, message_id: message.message_id });
    return result === false || result?.ok === false ? SECRET_NOT_DELETED : SECRET_DELETED;
  } catch {
    return SECRET_NOT_DELETED;
  }
}

// refuseAdminCommand answers an admin command the sender may not run here. A
// refused message with a secret would still show it to the chat, so the bot
// tries to delete it and says whether that worked.
async function refuseAdminCommand(message, text) {
  let reply = ADMIN_ONLY_TEXT;
  if (SECRET_COMMANDS.has(commandWord(text))) {
    reply += `\n${await deleteSecretMessage(message)}`;
  }
  await sendReply(message.chat.id, reply);
}

async function handleSetup(message, text) {
  const chatId = message.chat.id;
  const fields = text.split(/\s+/);
  if (fields.length !== 3) {
    // A message with the wrong number of fields may still carry the token.
    const note = fields.length > 1 ? `\n${await deleteSecretMessage(message)}` : '';
    await sendReply(chatId, `Usage: /setup <https-url> <token>${note}`);
    return;
  }
  let note = await deleteSecretMessage(message);
  if (note === SECRET_NOT_DELETED) note += ` ${ROTATE_TOKEN}`;
  try {
    await setupBridge(fields[1], fields[2], chatId);
  } catch (err) {
    await sendReply(chatId, `Error: ${err.message}\n${note}`);
    return;
  }
  await sendReply(chatId, `Bridge URL and token saved.\n${note}`);
}

// agentCommandRefusal returns the reply for a command a user may not run here,
// or ''. The Go bot refuses an agent model in /model for a user, but runs
// /research and a preset with an agent model with admin withheld from the
// agent. tgcloud allows those two only when the bridge honours
// "sender_admin": false; an older bridge would run the agent as admin.
async function agentCommandRefusal(chatId, command) {
  const model = modelCommandArgument(command);
  if (model !== null) return isAgentModel(model) ? AGENT_MODEL_ADMIN_ONLY_TEXT : '';
  const research = commandWord(command) === '/research';
  const preset = presetUseName(command);
  if (!research && preset === null) return '';
  if (await bridgeLowersPrivilege(chatId)) return '';
  if (research) return ADMIN_ONLY_TEXT;
  const data = await callBridge('/router/presets');
  const found = (data?.presets || []).find((p) => p?.name === preset);
  return found && isAgentModel(found.model) ? AGENT_MODEL_ADMIN_ONLY_TEXT : '';
}

// forwardCommand runs a bot command on the bridge, after a confirmation for a
// dangerous one. A sender who is not an admin in a private chat is sent as a
// non-admin, so the bridge withholds admin rights as for its own bot's users.
async function forwardCommand(chatId, command, isPrivateAdmin) {
  const refusal = isPrivateAdmin ? '' : await agentCommandRefusal(chatId, command);
  if (refusal) {
    await sendReply(chatId, refusal);
    return;
  }
  if (isDangerousCommand(command)) {
    await requestServerlessApproval(chatId, confirmationCommand(command));
    return;
  }
  const data = await callBridgeCommand(chatId, command, isPrivateAdmin);
  await sendReply(chatId, data.reply || JSON.stringify(data));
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
      await refuseAdminCommand(message, text);
      return;
    }
    if (commandWord(text) === '/setup') {
      await handleSetup(message, text);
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
      await forwardCommand(chatId, prompt, adminAllowed(role, userId, chatId));
      return;
    }

    await enqueueInference(userId, chatId, prompt);
    await sendReply(chatId, 'Request queued; Tiiny Bridge will answer here when it is ready.');
  } catch (err) {
    await sendReply(chatId, `Error: ${err.message}`);
  }
}

