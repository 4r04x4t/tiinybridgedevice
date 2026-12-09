import { table, integer, text } from 'sdk/db';

export const allowedUsers = table('allowed_users', {
  userId: integer('user_id').primaryKey(),
  note: text('note').notNull().default(''),
  role: text('role').notNull().default('user'),
  quota: integer('quota').notNull().default(0),
});

export const chatHistory = table('chat_history', {
  id: integer('id').primaryKey({ autoIncrement: true }),
  userId: integer('user_id').notNull(),
  chatId: integer('chat_id').notNull().default(0),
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

export const chatSettings = table('chat_settings', {
  chatId: integer('chat_id').primaryKey(),
  userId: integer('user_id').notNull(),
  model: text('model').notNull().default(''),
  preset: text('preset').notNull().default(''),
  systemPrompt: text('system_prompt').notNull().default(''),
  language: text('language').notNull().default('en'),
  voiceMode: integer('voice_mode').notNull().default(0),
  updatedAt: integer('updated_at').notNull(),
});

export const usageLog = table('usage_log', {
  id: integer('id').primaryKey({ autoIncrement: true }),
  userId: integer('user_id').notNull(),
  chatId: integer('chat_id').notNull(),
  model: text('model').notNull().default(''),
  promptTokens: integer('prompt_tokens').notNull().default(0),
  completionTokens: integer('completion_tokens').notNull().default(0),
  totalTokens: integer('total_tokens').notNull().default(0),
  createdAt: integer('created_at').notNull(),
});

export const alertsState = table('alerts_state', {
  key: text('key').primaryKey(),
  state: text('state').notNull().default('{}'),
  updatedAt: integer('updated_at').notNull(),
});

