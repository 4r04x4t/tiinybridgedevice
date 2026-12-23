export function isUserAllowed(userId, configuredIDs, databaseRows) {
  if (!Number.isInteger(userId)) {
    return false;
  }
  return configuredIDs.includes(userId) ||
    databaseRows.some((row) => Number(row.userId) === userId);
}

export function splitMessage(text, maxUnits = 4000) {
  const chunks = [];
  let chunk = '';
  let units = 0;
  for (const character of String(text || '')) {
    const nextUnits = character.length;
    if (units + nextUnits > maxUnits && chunk) {
      chunks.push(chunk);
      chunk = '';
      units = 0;
    }
    chunk += character;
    units += nextUnits;
  }
  if (chunk || chunks.length === 0) {
    chunks.push(chunk || '(empty)');
  }
  return chunks;
}

// clipText cuts text to at most maxUnits UTF-16 units without splitting a
// surrogate pair, and marks a cut with an ellipsis.
export function clipText(text, maxUnits) {
  const value = String(text ?? '');
  if (value.length <= maxUnits) return value;
  let out = '';
  for (const ch of value) {
    if (out.length + ch.length > maxUnits - 1) break;
    out += ch;
  }
  return `${out}…`;
}

const BRIDGE_ERROR_DETAIL_UNITS = 150;

// bridgeErrorMessage returns a short, single-line error for a failed bridge
// call: the status plus the message of an OpenAI-shaped error body. Any other
// body (an HTML page from a tunnel, a long upstream dump) is left out, since
// the text is shown in chats, inline results and callback answers.
export function bridgeErrorMessage(status, body) {
  let detail = '';
  try {
    const error = JSON.parse(body)?.error;
    detail = typeof error === 'string' ? error : String(error?.message ?? '');
  } catch {
    detail = '';
  }
  detail = clipText(detail.replace(/\s+/g, ' ').trim(), BRIDGE_ERROR_DETAIL_UNITS);
  return detail ? `Bridge HTTP ${status}: ${detail}` : `Bridge HTTP ${status}`;
}

export function parseModelCommand(raw) {
  const command = String(raw || '').trim();
  const match = /^\/(load|unload)\s+(\S+)\s*$/.exec(command);
  return match ? `/${match[1]} ${match[2]}` : null;
}

// The bridge splits and trims commands with Go's unicode.IsSpace (strings.Fields,
// strings.TrimSpace). JavaScript's \s differs (it lacks U+0085 and has U+FEFF),
// so the same set is spelled out here to see a command exactly as the bridge does.
const GO_SPACE = '\t\n\v\f\r \u0085   -     　';
const GO_SPACES = new RegExp(`[${GO_SPACE}]+`, 'u');
const GO_EDGE_SPACES = new RegExp(`^[${GO_SPACE}]+|[${GO_SPACE}]+$`, 'gu');

function goTrim(text) {
  return String(text || '').replace(GO_EDGE_SPACES, '');
}

function goFields(text) {
  return goTrim(text).split(GO_SPACES).filter(Boolean);
}

// goLower lowercases like Go's strings.ToLower: one rune at a time, so U+0130
// becomes a plain "i" as on the bridge, not "i" plus a combining dot.
function goLower(word) {
  return Array.from(word, (ch) => (ch === 'İ' ? 'i' : ch.toLowerCase())).join('');
}

// commandWord returns the lower-case command of a message ("/logs" for
// "/Logs@my_bot error"), or '' when the text is not a command (Go tgCommandWord).
export function commandWord(text) {
  const first = goFields(text)[0] || '';
  if (!first.startsWith('/')) return '';
  return goLower(first).split('@')[0];
}

// normalizeCommand returns the text with its command word in the canonical form
// the bridge dispatcher uses (Go tgNormalizeCommand): lower case and without the
// "@botname" suffix. The arguments are not changed.
export function normalizeCommand(text) {
  const trimmed = goTrim(text);
  const word = commandWord(trimmed);
  if (!word) return trimmed;
  return word + trimmed.slice(goFields(trimmed)[0].length);
}

// Commands that must be confirmed before they run: the same lists as Go
// tgConfirmCommands and tgConfirmPrefixes. The bridge runs a forwarded command
// without asking, so a command missing here runs at once
// (tests/go-command-lists.test.mjs compares the lists).
const CONFIRM_COMMANDS = new Set([
  '/unload_all',
  '/hf_unload_all',
  '/clear_logs',
  '/wg_setup',
  '/tiiny_reboot',
  '/tiiny_shutdown',
  '/power off',
  '/restart',
  '/router_wifi off',
]);
const CONFIRM_PREFIXES = [
  '/hf_del ', '/hf_unload ', '/vault_delete ', '/download ', '/model_delete ',
  '/benchmark_rerun ', '/benchmark_cancel ',
];

// confirmationCommand returns the canonical command with single spaces, the
// form that is checked, stored for the approval and forwarded once approved.
export function confirmationCommand(raw) {
  return goFields(normalizeCommand(raw)).join(' ');
}

export function isDangerousCommand(raw) {
  const command = confirmationCommand(raw);
  return CONFIRM_COMMANDS.has(command) ||
    CONFIRM_PREFIXES.some((prefix) => command.startsWith(prefix));
}

// userRole returns 'admin', 'user' or null (not allowed). The IDs configured
// in the source are the operator's and count as admins; a database row is an
// admin only with role 'admin' (the column defaults to 'user').
export function userRole(userId, adminIDs, databaseRows) {
  if (!Number.isInteger(userId)) return null;
  if (adminIDs.includes(userId)) return 'admin';
  const row = databaseRows.find((r) => Number(r.userId) === userId);
  if (!row) return null;
  return String(row.role || '').trim().toLowerCase() === 'admin' ? 'admin' : 'user';
}

// Commands every allowed user may run: the same list as Go tgUserCommands.
// Every other slash command is an admin command, so a command added later is
// restricted until it is listed here on purpose.
const USER_COMMANDS = new Set([
  '/start', '/menu', '/help', '/status', '/models', '/usage',
  '/vault', '/img', '/tts', '/web', '/ask', '/research', '/translate',
  '/new', '/system', '/model', '/temperature', '/thinking', '/regenerate', '/whoami',
  '/preset', '/presets', '/donate', '/about',
]);

// Inline buttons that lead to an admin command (Go tgAdminCallbacks).
export const ADMIN_CALLBACKS = new Set(['menu:logs', 'menu:bench']);

export const ADMIN_ONLY_TEXT = 'This command is only for bot admins, in a private chat with the bot.';

function isAdminCommand(text) {
  const word = commandWord(text);
  return word !== '' && !USER_COMMANDS.has(word);
}

// isAdminRequest reports whether a normalised message needs admin rights,
// including a command passed on through "/ask /command".
export function isAdminRequest(text) {
  if (isAdminCommand(text)) return true;
  return commandWord(text) === '/ask' && isAdminCommand(normalizeCommand(text.slice(4)));
}

// adminAllowed mirrors Go tgAdminAllowed: an admin, in their private chat with
// the bot (whose chat ID is the user ID), so admin replies never reach a group.
export function adminAllowed(role, userId, chatId) {
  return role === 'admin' && Number.isInteger(userId) && chatId === userId;
}

export function parseApprovalCallback(raw) {
  const match = /^(s4a|s4r):(.+)$/.exec(String(raw || ''));
  if (!match) return null;
  return { action: match[1] === 's4a' ? 'approve' : 'reject', id: match[2] };
}

export function parseBridgeApprovalCallback(raw) {
  const match = /^(cfm|cxl):(.+)$/.exec(String(raw || ''));
  if (!match) return null;
  return { action: match[1] === 'cfm' ? 'approve' : 'reject', id: match[2] };
}

export const AGENT_MODEL_ADMIN_ONLY_TEXT =
  'Agent models (tiiny-agent:...) can only be selected by a bot admin, in a private chat with the bot.';

// isAgentModel mirrors Go parseTiinyAgentModel: "tiiny-agent" or a model that
// starts with "tiiny-agent:", trimmed and in any letter case. Such a model runs
// an agent, and with the admin bridge token tgcloud sends, as an admin.
export function isAgentModel(model) {
  const name = goLower(goTrim(model));
  return name === 'tiiny-agent' || name.startsWith('tiiny-agent:');
}

// modelCommandArgument returns the model of a normalised "/model <id>"
// command, or null for any other text.
export function modelCommandArgument(command) {
  if (commandWord(command) !== '/model') return null;
  return goTrim(command.slice('/model'.length));
}

// presetUseName returns the preset of a normalised "/preset use <name>"
// command, matched like the Go dispatcher, or null for any other text.
export function presetUseName(command) {
  return command.startsWith('/preset use ') ? goTrim(command.slice('/preset use '.length)) : null;
}
