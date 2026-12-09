import test from 'node:test';
import assert from 'node:assert/strict';
import { isDangerousCommand, isUserAllowed, parseApprovalCallback, parseModelCommand, splitMessage } from '../lib/utils.js';

test('whitelist is default deny and accepts configured or database IDs', () => {
  assert.equal(isUserAllowed(undefined, [7], []), false);
  assert.equal(isUserAllowed(7, [7], []), true);
  assert.equal(isUserAllowed(8, [], [{ userId: 8 }]), true);
  assert.equal(isUserAllowed(9, [], []), false);
});

test('message splitting preserves surrogate pairs', () => {
  const chunks = splitMessage('a😀b', 3);
  assert.deepEqual(chunks, ['a😀', 'b']);
  assert.equal(chunks.join(''), 'a😀b');
});

test('model command parser is allowlisted', () => {
  assert.equal(parseModelCommand('/load local-model'), '/load local-model');
  assert.equal(parseModelCommand('/unload local-model'), '/unload local-model');
  assert.equal(parseModelCommand('/restart'), null);
  assert.equal(parseModelCommand('/load one extra'), null);
});

test('serverless approval callbacks are bounded and parsed', () => {
  assert.equal(isDangerousCommand('/power off'), true);
  assert.equal(isDangerousCommand('/status'), false);
  assert.deepEqual(parseApprovalCallback('s4a:abc123'), { action: 'approve', id: 'abc123' });
  assert.equal(parseApprovalCallback('menu:status'), null);
});
