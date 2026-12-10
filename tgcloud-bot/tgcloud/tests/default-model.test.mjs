import test from 'node:test';
import assert from 'node:assert/strict';
import { readdir, readFile } from 'node:fs/promises';
import { sdk, loadModule } from './support/load.mjs';

// DEFAULT_MODEL is the model of every user's plain chat, inline query and
// Mini App ask without a saved model, all sent with the admin bridge token.
// An agent model there would run an agent with admin rights for every user,
// so it is refused with a clear log line and no default model is sent.
const { DEFAULT_MODEL, chatDefaultModel } = await loadModule('lib/bridge.js');
const { default: bridgeReply } = await loadModule('tasks/bridge_reply.js');

function captureErrors() {
  const lines = [];
  const original = console.error;
  console.error = (...args) => { lines.push(args.join(' ')); };
  return { lines, restore: () => { console.error = original; } };
}

test('an agent model as DEFAULT_MODEL is dropped with a clear error', () => {
  for (const model of ['tiiny-agent', ' Tiiny-Agent:ops ']) {
    const log = captureErrors();
    try {
      assert.equal(chatDefaultModel(model), '', model);
    } finally {
      log.restore();
    }
    assert.equal(log.lines.length, 1, model);
    assert.match(log.lines[0], /DEFAULT_MODEL .*agent model.*no default model/);
  }
});

test('an ordinary DEFAULT_MODEL is kept without a log line', () => {
  const log = captureErrors();
  try {
    assert.equal(chatDefaultModel('llama3'), 'llama3');
    assert.equal(chatDefaultModel(''), '');
    assert.equal(chatDefaultModel(), DEFAULT_MODEL);
  } finally {
    log.restore();
  }
  assert.deepEqual(log.lines, []);
});

test('the queued chat reply sends the checked default model', async () => {
  sdk.resetSdk();
  sdk.seedBridge();
  sdk.state.tables.pending_requests = [{ id: 'r1', chatId: 9, prompt: 'hi', status: 'queued', attempts: 0 }];
  sdk.state.fetchImpl = async () => sdk.jsonResponse(202, { id: 'job' });
  await bridgeReply({ requestId: 'r1' });
  const [call] = sdk.callsOf('fetch');
  assert.equal(JSON.parse(call.init.body).model, chatDefaultModel());
});

// Every module that needs the default model takes it from chatDefaultModel,
// so no caller can send an unchecked agent model.
test('no module reads DEFAULT_MODEL except through chatDefaultModel', async () => {
  const root = new URL('../', import.meta.url);
  for (const dir of ['handlers', 'tasks', 'endpoints', 'lib']) {
    for (const name of await readdir(new URL(`${dir}/`, root))) {
      if (!name.endsWith('.js') || `${dir}/${name}` === 'lib/bridge.js') continue;
      const source = await readFile(new URL(`${dir}/${name}`, root), 'utf8');
      assert.doesNotMatch(source, /DEFAULT_MODEL/, `${dir}/${name}`);
    }
  }
});
