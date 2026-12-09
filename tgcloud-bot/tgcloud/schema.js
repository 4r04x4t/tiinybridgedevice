import { table, integer, text } from 'sdk/db';

export const allowedUsers = table('allowed_users', {
  userId: integer('user_id').primaryKey(),
  note: text('note').notNull().default(''),
});

export const chatHistory = table('chat_history', {
  id: integer('id').primaryKey({ autoIncrement: true }),
  userId: integer('user_id').notNull(),
  prompt: text('prompt').notNull(),
  reply: text('reply').notNull(),
  createdAt: integer('created_at').notNull(),
});

export const pendingRequests = table('pending_requests', {
  id: text('id').primaryKey(),
  userId: integer('user_id').notNull(),
  chatId: integer('chat_id').notNull(),
  prompt: text('prompt').notNull(),
  attempts: integer('attempts').notNull().default(0),
  status: text('status').notNull().default('queued'),
  lastError: text('last_error').notNull().default(''),
  createdAt: integer('created_at').notNull(),
  updatedAt: integer('updated_at').notNull(),
});

