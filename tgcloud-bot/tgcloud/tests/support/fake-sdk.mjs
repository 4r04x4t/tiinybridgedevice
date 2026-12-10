// In-memory stand-in for the Telegram Serverless 'sdk' module. Every Bot API
// call and every fetch is recorded in state.calls; state.apiImpl and
// state.fetchImpl let a test decide what they return or throw.
export const state = {
  calls: [],
  kv: new Map(),
  tables: {},
  apiImpl: {},
  fetchImpl: null,
};

export function resetSdk() {
  state.calls = [];
  state.kv = new Map();
  state.tables = {};
  state.apiImpl = {};
  state.fetchImpl = null;
}

export function callsOf(method) {
  return state.calls.filter((call) => call.method === method).map((call) => call.args);
}

export const api = new Proxy({}, {
  get(_target, method) {
    return async (args) => {
      state.calls.push({ method, args });
      const impl = state.apiImpl[method];
      return impl ? impl(args) : true;
    };
  },
});

export const kv = {
  async get(key) {
    return state.kv.has(key) ? state.kv.get(key) : null;
  },
  async set(key, value) {
    state.kv.set(key, value);
  },
  async add(key, value) {
    if (state.kv.has(key)) return false;
    state.kv.set(key, value);
    return true;
  },
  async delete(key) {
    state.kv.delete(key);
  },
};

function rowsOf(table) {
  state.tables[table.__table] ||= [];
  return state.tables[table.__table];
}

function selectQuery() {
  let source = null;
  const conditions = [];
  const query = {
    from(table) { source = table; return query; },
    where(condition) { conditions.push(condition); return query; },
    orderBy() { return query; },
    limit() { return query; },
    async all() {
      return rowsOf(source).filter((row) => conditions.every((c) => row[c.key] === c.value));
    },
  };
  return query;
}

const done = { run: async () => {}, where: () => done, onConflictDoUpdate: () => done };

export const db = {
  select: () => selectQuery(),
  insert: (table) => ({
    values: (row) => ({
      ...done,
      run: async () => { rowsOf(table).push(row); },
    }),
  }),
  update: () => ({ set: () => done }),
  delete: () => done,
};

export const tasks = {
  async enqueue(name, payload, options) {
    state.calls.push({ method: 'tasks.enqueue', args: { name, payload, options } });
  },
};

export async function fetch(url, init) {
  state.calls.push({ method: 'fetch', args: { url, init } });
  if (!state.fetchImpl) throw new Error('no fetch stub');
  return state.fetchImpl(url, init);
}

export class EndpointError extends Error {}

// jsonResponse builds a minimal fetch Response for state.fetchImpl.
export function jsonResponse(status, body) {
  const text = typeof body === 'string' ? body : JSON.stringify(body);
  return { ok: status >= 200 && status < 300, status, text: async () => text };
}

// seedBridge stores a configured bridge, as /setup does.
export function seedBridge() {
  state.kv.set('bridge_url', 'https://bridge.example');
  state.kv.set('bridge_token', 'placeholder');
}
