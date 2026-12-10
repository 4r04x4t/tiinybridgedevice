import { api } from 'sdk';
import { callBridge, getUserRole, isDuplicateUpdate } from '../lib/bridge.js';
import { takeServerlessApproval } from '../lib/approval.js';
import {
  ADMIN_CALLBACKS,
  ADMIN_ONLY_TEXT,
  adminAllowed,
  parseApprovalCallback,
  clipText,
  parseBridgeApprovalCallback,
} from '../lib/utils.js';

const MENU_COMMANDS = {
  'menu:status': '/status',
  'menu:models': '/models',
  'menu:running': '/running',
  'menu:logs': '/logs',
  'menu:bench': '/benchmark smoke',
  'menu:donate': '/donate',
};

export default async function (query, ctx) {
  const userId = query.from?.id;
  const chatId = query.message?.chat?.id;
  const role = await getUserRole(userId);
  if (!role) {
    await api.answerCallbackQuery({ callback_query_id: query.id, text: 'Access denied' });
    return;
  }
  if (await isDuplicateUpdate(ctx?.update?.update_id)) return;
  if (needsAdmin(query.data) && !adminAllowed(role, userId, chatId)) {
    await finish(query.id, ADMIN_ONLY_TEXT);
    return;
  }

  try {
    const serverless = parseApprovalCallback(query.data);
    if (serverless) {
      const pending = await takeServerlessApproval(serverless.id);
      if (!pending || pending.chatId !== chatId) {
        await finish(query.id, 'Approval expired or invalid.');
        return;
      }
      if (serverless.action === 'reject') {
        await api.sendMessage({ chat_id: chatId, text: 'Action canceled.' });
        await finish(query.id, 'Canceled');
        return;
      }
      const result = await callBridge('/router/telegram/command', 'POST', {
        chat_id: chatId,
        text: pending.command,
      });
      await api.sendMessage({ chat_id: chatId, text: result.reply || JSON.stringify(result) });
      await finish(query.id, 'Approved');
      return;
    }

    const bridgeApproval = parseBridgeApprovalCallback(query.data);
    if (bridgeApproval) {
      await callBridge(`/router/telegram/approvals/${encodeURIComponent(bridgeApproval.id)}`, 'POST', {
        action: bridgeApproval.action,
      });
      await finish(query.id, bridgeApproval.action === 'approve' ? 'Approved' : 'Canceled');
      return;
    }

    const command = MENU_COMMANDS[query.data];
    if (!command) {
      await finish(query.id, 'Unknown action');
      return;
    }
    const result = await callBridge('/router/telegram/command', 'POST', { chat_id: chatId, text: command });
    await api.sendMessage({ chat_id: chatId, text: result.reply || JSON.stringify(result) });
    await finish(query.id, 'OK');
  } catch (error) {
    await finish(query.id, `Error: ${error.message}`);
  }
}

// needsAdmin reports whether a button leads to an admin command: the admin
// menu buttons and every confirmation of a pending (dangerous) command.
function needsAdmin(data) {
  return ADMIN_CALLBACKS.has(data) ||
    parseApprovalCallback(data) !== null ||
    parseBridgeApprovalCallback(data) !== null;
}

// Telegram allows at most 200 characters in a callback answer.
const CALLBACK_TEXT_UNITS = 200;

// finish answers the button press. A failed answer (too late, or refused) is
// logged and not rethrown, so the error path of the handler cannot reject.
async function finish(callbackQueryID, text) {
  try {
    await api.answerCallbackQuery({
      callback_query_id: callbackQueryID,
      text: clipText(text, CALLBACK_TEXT_UNITS),
    });
  } catch (error) {
    console.error(`answerCallbackQuery: ${error?.message || error}`);
  }
}
