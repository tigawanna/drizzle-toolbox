import { relations } from "drizzle-orm";
import { pgEnum, pgTable, text, uuid, varchar } from "drizzle-orm/pg-core";
import { createId } from "@paralleldrive/cuid2";
import { orders } from "./orders";
import { timestamps } from "./shared";

export const role = pgEnum("role", ["admin", "customer"]);

/** People who can sign in. */
export const users = pgTable("users", {
  id: uuid("id").primaryKey().defaultRandom(),
  // Always lower case.
  email: varchar("email", { length: 255 }).notNull().unique(), // checked by zod
  role: role("role").notNull().default("customer"),
  publicId: text("public_id").$defaultFn(() => createId()),
  ...timestamps,
});

export const usersRelations = relations(users, ({ many }) => ({
  orders: many(orders),
}));

export type User = typeof users.$inferSelect;
