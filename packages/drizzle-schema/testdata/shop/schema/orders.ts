import { relations, sql } from "drizzle-orm";
import {
  check,
  foreignKey,
  index,
  integer,
  pgTable,
  primaryKey,
  text,
  uuid,
} from "drizzle-orm/pg-core";
import { users } from "./users";
import { timestamps } from "./shared";

export const orders = pgTable(
  "orders",
  {
    id: uuid("id").primaryKey().defaultRandom(),
    userId: uuid("user_id")
      .notNull()
      .references(() => users.id, { onDelete: "cascade" }),
    total: integer("total").notNull().default(0),
    note: text("note").$type<"a" | Map<string, () => void>>(),
    ...timestamps,
  },
  (t) => [
    index("orders_user_idx").on(t.userId, t.total.desc()),
    check("orders_total_positive", sql`${t.total} >= 0`),
  ],
);

export const orderItems = pgTable("order_items", {
  orderId: uuid("order_id").notNull(),
  line: integer("line").notNull(),
  sku: text("sku").notNull(),
}, (t) => [
  primaryKey({ columns: [t.orderId, t.line] }),
  foreignKey({ columns: [t.orderId], foreignColumns: [orders.id] }).onDelete("cascade"),
]);

export const ordersRelations = relations(orders, ({ one, many }) => ({
  user: one(users, { fields: [orders.userId], references: [users.id] }),
  items: many(orderItems),
}));
