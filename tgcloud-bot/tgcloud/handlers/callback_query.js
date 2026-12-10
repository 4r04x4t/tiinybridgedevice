import { api } from 'sdk';
import { callBridge, callBridgeCommand, getUserRole, isDuplicateUpdate } from '../lib/bridge.js';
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
  'menu:logs': '/logs',
  'menu:bench': '/benchmark smoke',
  'menu:donate': '/donate',
};

// Buttons that read a bridge path directly. /running is an admin command on the
// bridge, but the Go bot's Running button shows every user the device list.
const MENU_PATHS = {
  'menu:running': '/api/v1/models/running',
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
      // Only an admin in a private chat gets here (needsAdmin).
      const result = await callBridgeCommand(chatId, pending.command, true);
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

    if (MENU_PATHS[query.data]) {
      const data = await callBridge(MENU_PATHS[query.data]);
      await api.sendMessage({ chat_id: chatId, text: JSON.stringify(data, null, 2) });
      await finish(query.id, 'OK');
      return;
    }
    const command = MENU_COMMANDS[query.data];
    if (!command) {
      await finish(query.id, 'Unknown action');
      return;
    }
    const result = await callBridgeCommand(chatId, command, adminAllowed(role, userId, chatId));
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
