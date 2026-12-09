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

export function parseModelCommand(raw) {
  const command = String(raw || '').trim();
  const match = /^\/(load|unload)\s+(\S+)\s*$/.exec(command);
  return match ? `/${match[1]} ${match[2]}` : null;
}

export function isDangerousCommand(raw) {
  const command = String(raw || '').trim();
  return new Set([
    '/unload_all',
    '/tiiny_reboot',
    '/tiiny_shutdown',
    '/power off',
    '/restart',
    '/router_wifi off',
  ]).has(command);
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
