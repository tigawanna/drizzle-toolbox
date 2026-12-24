import { sqliteTable, type AnySQLiteColumn } from "drizzle-orm/sqlite-core";
import { defineRelations } from "drizzle-orm";

export const folders = sqliteTable("folders", (t) => ({
  id: t.integer().primaryKey({ autoIncrement: true }),
  parentId: t.integer().references((): AnySQLiteColumn => folders.id),
  displayName: t.text().notNull(),
}));

export const notes = sqliteTable("notes", (t) => ({
  id: t.integer().primaryKey(),
  folderId: t.integer(),
  body: t.text({ mode: "json" }),
}));

export const relations = defineRelations({ folders, notes }, (r) => ({
  notes: {
    folder: r.one.folders({ from: r.notes.folderId, to: r.folders.id }),
  },
}));
