// In-memory stand-in for the Telegram Serverless 'sdk/db' schema helpers.
function column(name) {
  const col = { name };
  for (const method of ['primaryKey', 'notNull', 'default']) {
    col[method] = () => col;
  }
  return col;
}

export const integer = column;
export const text = column;

export function table(name, columns) {
  for (const [key, col] of Object.entries(columns)) {
    col.key = key;
  }
  return { __table: name, ...columns };
}

export const eq = (col, value) => ({ key: col.key, value });
export const desc = (col) => col;
export const and = (...conditions) => ({ and: conditions });
export const lte = (col, value) => ({ key: col.key, lte: value });
