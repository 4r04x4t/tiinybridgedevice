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

