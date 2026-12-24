// Runs inside goja (a JavaScript engine written in Go), never in Node.
//
// The project's schema is bundled with esbuild and every "drizzle-orm" import is
// pointed here. These stand-ins do not build queries: they write down what the
// schema asked for (tables, columns, keys, relations) so Go can read it back.
(function (global) {
  "use strict";

  var ENV_PLACEHOLDER = "postgres://placeholder:placeholder@localhost:5432/placeholder";
  var META = Symbol("erd:table");
  var COL = Symbol("erd:column");
  var BUILDER = Symbol("erd:builder");
  var SQL = Symbol("erd:sql");
  var ENUM = Symbol("erd:enum");
  var RELS = Symbol("erd:relations");
  var EXTRA = Symbol("erd:extra");
  var VIEW = Symbol("erd:view");
  var warnings = [];
  var state = { casing: "", file: "" };

  // ---- A value that accepts anything done to it ----------------------------
  // Third-party packages (zod, cuid2, dotenv...) become this, so a schema that
  // calls them at import time still loads.
  function universal() {
    var f = function () {};
    var p = new Proxy(f, {
      get: function (_t, key) {
        if (key === Symbol.toPrimitive) return function () { return ""; };
        if (key === Symbol.iterator) return function () { return [][Symbol.iterator](); };
        if (key === "then" || key === META || key === COL || key === BUILDER || key === SQL ||
          key === ENUM || key === RELS || key === EXTRA || key === VIEW) return undefined;
        if (key === "toString" || key === "valueOf") return function () { return ""; };
        if (key === "prototype") return f.prototype;
        return p;
      },
      apply: function () { return p; },
      construct: function () { return p; },
      set: function () { return true; },
      has: function () { return false; },
    });
    return p;
  }

  // esbuild copies a CommonJS module's own keys and keeps its prototype, so a
  // prototype that answers every name lets `import { anything }` work.
  function openModule(known, fallback) {
    var proto = new Proxy({}, {
      get: function (_t, key) {
        if (typeof key === "symbol" || key === "__esModule" || key === "then") return undefined;
        return fallback(key);
      },
    });
    var mod = Object.create(proto);
    for (var k in known) mod[k] = known[k];
    return mod;
  }

  // ---- Names ---------------------------------------------------------------
  function words(s) {
    return s.replace(/['\u2019]/g, "").match(/[\da-z]+|[A-Z]+(?![a-z])|[A-Z][\da-z]+/g) || [];
  }
  function applyCasing(key, casing) {
    if (casing === "snake_case") return words(key).map(function (w) { return w.toLowerCase(); }).join("_");
    if (casing === "camelCase") {
      return words(key).reduce(function (acc, w, i) {
        return acc + (i === 0 ? w.toLowerCase() : w[0].toUpperCase() + w.slice(1));
      }, "");
    }
    return key;
  }

  // ---- SQL and literal rendering -------------------------------------------
  function render(v) {
    if (v === undefined) return "";
    if (v === null) return "null";
    if (typeof v === "function" && !v[SQL] && !v[COL]) return "() => …";
    if (v[SQL]) return v[SQL].text();
    if (v[COL]) return '"' + v[COL].name + '"';
    if (v[META]) return '"' + v[META].name + '"';
    if (v instanceof Date) return v.toISOString();
    if (typeof v === "string") return "'" + v + "'";
    if (typeof v === "bigint") return String(v);
    try { return JSON.stringify(v); } catch (_e) { return String(v); }
  }
  function makeSQL(textFn) {
    var o = {};
    o[SQL] = { text: textFn };
    ["as", "mapWith", "inlineParams", "append", "if", "getSQL"].forEach(function (m) {
      o[m] = function () { return o; };
    });
    return o;
  }
  function sql(strings) {
    var params = Array.prototype.slice.call(arguments, 1);
    return makeSQL(function () {
      var out = "";
      for (var i = 0; i < strings.length; i++) {
        out += strings[i];
        if (i < params.length) out += render(params[i]);
      }
      return out.trim();
    });
  }
  sql.raw = function (s) { return makeSQL(function () { return String(s); }); };
  sql.identifier = function (s) { return makeSQL(function () { return '"' + s + '"'; }); };
  sql.empty = function () { return makeSQL(function () { return ""; }); };
  sql.join = function (parts, sep) {
    return makeSQL(function () { return parts.map(render).join(sep ? render(sep) : ""); });
  };
  sql.param = sql.placeholder = function (v) { return makeSQL(function () { return render(v); }); };

  // ---- Columns -------------------------------------------------------------
  // `timestamp("created_at", {...}).notNull()` : the name and config are both
  // optional, and each chained call is recorded.
  function column(type, args, info) {
    var name, config;
    if (typeof args[0] === "string") { name = args[0]; config = args[1]; }
    else { config = args[0]; }
    var b = {
      type: type, name: name, config: config, info: info || {}, notNull: false, primaryKey: false,
      unique: false, uniqueName: undefined, hasDefault: false, default: undefined, defaultKind: "",
      onUpdate: false, generated: "", identity: "", autoIncrement: false, dimensions: 0, refs: [], calls: [],
    };
    if (/^(small|big)?serial$/.test(type)) { b.notNull = true; b.hasDefault = true; b.autoIncrement = true; }
    var self;
    var methods = {
      notNull: function () { b.notNull = true; },
      primaryKey: function (c) {
        b.primaryKey = true; b.notNull = true;
        // In SQLite an integer primary key is the row's own ID, so it fills itself in.
        if (b.info.dialect === "sqlite" && (type === "integer" || type === "int")) b.hasDefault = true;
        if (c && c.autoIncrement) b.autoIncrement = true;
      },
      autoincrement: function () { b.autoIncrement = true; b.hasDefault = true; },
      unique: function (n) { b.unique = true; if (typeof n === "string") b.uniqueName = n; },
      default: function (v) { b.hasDefault = true; b.default = v; b.defaultKind = "value"; },
      defaultNow: function () { b.hasDefault = true; b.defaultKind = "now"; },
      defaultRandom: function () { b.hasDefault = true; b.defaultKind = "random"; },
      $defaultFn: function () { b.hasDefault = true; b.defaultKind = "runtime"; },
      $onUpdateFn: function () { b.onUpdate = true; b.hasDefault = true; if (!b.defaultKind) b.defaultKind = "runtime"; },
      onUpdateNow: function () { b.onUpdate = true; b.hasDefault = true; },
      generatedAlwaysAs: function (v) { b.generated = render(typeof v === "function" && !v[SQL] ? v() : v) || "expression"; b.hasDefault = true; },
      generatedAlwaysAsIdentity: function () { b.identity = "always"; b.hasDefault = true; b.notNull = true; },
      generatedByDefaultAsIdentity: function () { b.identity = "by default"; b.hasDefault = true; b.notNull = true; },
      array: function (d) { b.dimensions += typeof d === "string" ? (d.match(/\[/g) || [""]).length : 1; },
      references: function (fn, actions) { b.refs.push({ fn: fn, actions: actions || {} }); },
    };
    methods.$default = methods.$defaultFn;
    methods.$onUpdate = methods.$onUpdateFn;
    self = new Proxy({}, {
      get: function (_t, key) {
        if (key === BUILDER) return b;
        if (typeof key === "symbol" || key === "then" || key === "toJSON") return undefined;
        return function () {
          b.calls.push(key);
          if (Object.prototype.hasOwnProperty.call(methods, key)) methods[key].apply(null, arguments);
          return self;
        };
      },
    });
    return self;
  }

  // A column once its table exists: what `users.id` and `t.id` give.
  function boundColumn(table, key, b) {
    var info = { table: table, key: key, builder: b, name: b.name || applyCasing(key, table.casing || state.casing), order: "" };
    function view(suffix) {
      return new Proxy({}, {
        get: function (_t, k) {
          if (k === COL) return { table: table, key: key, builder: b, name: info.name, order: suffix };
          if (k === "name") return info.name;
          if (k === "table") return table.proxy;
          if (k === "notNull" || k === "primary" || k === "hasDefault") return b[k === "primary" ? "primaryKey" : k];
          if (k === "enumValues") return (b.info.enumValues || (b.config && b.config.enum));
          if (typeof k === "symbol" || k === "then" || k === "toJSON") return undefined;
          return function () { return view(k === "asc" || k === "desc" ? k : suffix); };
        },
      });
    }
    return view("");
  }

  // ---- Tables --------------------------------------------------------------
  var allTables = [];
  function defineTable(name, columns, extra, opts) {
    var meta = {
      name: name, schema: opts.schema || "", dialect: opts.dialect, casing: opts.casing || "",
      file: state.file, columns: [], extra: extra, rls: !!opts.rls,
    };
    var target = {};
    if (typeof columns === "function") columns = columns(columnFactories(opts.dialect));
    meta.proxy = target;
    Object.keys(columns || {}).forEach(function (key) {
      var b = columns[key] && columns[key][BUILDER];
      if (!b) { warnings.push('Table "' + name + '": "' + key + '" is not a Drizzle column and was skipped.'); return; }
      var col = boundColumn(meta, key, b);
      target[key] = col;
      meta.columns.push({ key: key, col: col, b: b });
    });
    target[META] = meta;
    ["$inferSelect", "$inferInsert"].forEach(function (k) {
      Object.defineProperty(target, k, { value: {}, enumerable: false });
    });
    target.enableRLS = function () { meta.rls = true; return target; };
    Object.defineProperty(target, "enableRLS", { enumerable: false });
    allTables.push(target);
    return target;
  }
  function tableFn(opts) {
    var f = function (name, columns, extra) { return defineTable(name, columns, extra, opts); };
    f.withRLS = function (name, columns, extra) {
      return defineTable(name, columns, extra, Object.assign({}, opts, { rls: true }));
    };
    return f;
  }

  function enumFn(name, values, schema) {
    var list = Array.isArray(values) ? values : Object.values(values || {});
    var f = function () { return column("enum", arguments, { enumName: name, enumValues: list }); };
    f[ENUM] = { name: name, schema: schema || "", values: list.map(String), file: state.file };
    f.enumName = name;
    f.enumValues = list;
    return f;
  }

  function columnFactories(dialect) {
    return new Proxy({}, {
      get: function (_t, key) {
        if (typeof key === "symbol") return undefined;
        if (key === "customType") return customType;
        return function () { return column(key, arguments, { dialect: dialect }); };
      },
    });
  }
  function customType(params) {
    return function () {
      var config = typeof arguments[0] === "string" ? arguments[1] : arguments[0];
      var type = "custom";
      try { type = params.dataType(config) || type; } catch (_e) { /* keep "custom" */ }
      return column("customType", arguments, { sqlType: String(type) });
    };
  }

  // Indexes, uniques, checks, keys: things in a table's third argument.
  function named(kind, name) {
    var e = { kind: kind, name: typeof name === "string" ? name : "", columns: [], where: "", method: "", unique: kind === "uniqueIndex" };
    var self = new Proxy({}, {
      get: function (_t, key) {
        if (key === EXTRA) return e;
        if (typeof key === "symbol" || key === "then" || key === "toJSON") return undefined;
        return function () {
          var args = Array.prototype.slice.call(arguments);
          if (key === "on" || key === "onOnly") e.columns = args;
          else if (key === "using") { e.method = String(args[0]); e.columns = args.slice(1); }
          else if (key === "where") e.where = render(args[0]);
          else if (key === "nullsNotDistinct") e.nullsNotDistinct = true;
          else if (key === "onDelete") e.onDelete = args[0];
          else if (key === "onUpdate") e.onUpdate = args[0];
          return self;
        };
      },
    });
    return { e: e, self: self };
  }
  function primaryKey() {
    var a = arguments[0], n = named("primaryKey", a && a.name);
    n.e.columns = a && a.columns ? a.columns : Array.prototype.slice.call(arguments);
    return n.self;
  }
  function foreignKey(config) {
    var n = named("foreignKey", config && config.name);
    n.e.config = config;
    return n.self;
  }
  function check(name, expr) {
    var n = named("check", name);
    n.e.expr = expr;
    return n.self;
  }

  function view(name) {
    var v = new Proxy({}, {
      get: function (_t, key) {
        if (key === VIEW) return { name: name };
        if (typeof key === "symbol" || key === "then") return undefined;
        return function () { return v; };
      },
    });
    return v;
  }

  var DIALECTS = { pg: "postgresql", sqlite: "sqlite", mysql: "mysql", singlestore: "singlestore", mssql: "mssql", cockroach: "cockroach", gel: "gel" };
  function coreModule(prefix) {
    var dialect = DIALECTS[prefix];
    var base = { dialect: dialect };
    function schemaObject(name) {
      var s = {
        schemaName: name,
        table: tableFn({ dialect: dialect, schema: name }),
        enum: function (n, v) { return enumFn(n, v, name); },
        view: view, materializedView: view, sequence: universal(),
      };
      return s;
    }
    var known = {
      customType: customType, primaryKey: primaryKey, foreignKey: foreignKey, check: check,
      index: function (n) { return named("index", n).self; },
      uniqueIndex: function (n) { return named("uniqueIndex", n).self; },
      unique: function (n) { return named("unique", n).self; },
      snakeCase: { table: tableFn({ dialect: dialect, casing: "snake_case" }), view: view },
      camelCase: { table: tableFn({ dialect: dialect, casing: "camelCase" }), view: view },
      alias: function (t) { return t; },
      getTableConfig: universal(),
    };
    known[prefix + "Table"] = tableFn(base);
    known[prefix + "TableCreator"] = function (rename) {
      return function (name, columns, extra) { return defineTable(rename(name), columns, extra, base); };
    };
    known[prefix + "Schema"] = schemaObject;
    known[prefix + "Database"] = schemaObject;
    known[prefix + "Enum"] = prefix === "mysql" || prefix === "singlestore"
      // Here an enum is not a type of its own but a column: mysqlEnum("name", [...]) or mysqlEnum([...]).
      ? function (n, v) {
        var named = typeof n === "string", values = named ? v : n;
        return column(prefix + "Enum", named ? [n] : [], { dialect: dialect, enumValues: Array.isArray(values) ? values : Object.values(values || {}) });
      }
      : function (n, v) { return enumFn(n, v); };
    known[prefix + "View"] = view;
    known[prefix + "MaterializedView"] = view;
    [prefix + "Policy", prefix + "Role", prefix + "Sequence"].forEach(function (k) { known[k] = universal(); });
    return openModule(known, function (key) {
      // Any other lower-case name is a column type: text, integer, uuid, vector...
      if (/^[a-z]/.test(key)) return function () { return column(key, arguments, { dialect: dialect }); };
      return universal();
    });
  }

  // ---- Relations -----------------------------------------------------------
  function relations(table, build) {
    var r = {};
    r[RELS] = { version: 1, table: table, build: build };
    return r;
  }
  function defineRelations(schema, build) {
    var r = {};
    r[RELS] = { version: 2, schema: schema, build: build };
    return r;
  }

  function relationsV1(def, out) {
    var from = def.table && def.table[META];
    if (!from) return;
    function rel(kind) {
      return function (target, cfg) { return { kind: kind, target: target, cfg: cfg || {} }; };
    }
    var fields = def.build({ one: rel("one"), many: rel("many") }) || {};
    Object.keys(fields).forEach(function (name) {
      var f = fields[name], to = f && f.target && f.target[META];
      if (!to) return;
      out.push({
        name: name, kind: f.kind, from: id(from), to: id(to), alias: f.cfg.relationName || "",
        fields: keys(f.cfg.fields), references: keys(f.cfg.references),
      });
    });
  }
  function relationsV2(def, out) {
    if (!def.build) return;
    var schema = def.schema || {};
    function tableRef(t) {
      return new Proxy({}, { get: function (_t, key) {
        var col = t[key];
        if (!col || !col[COL]) return undefined;
        var ref = { ref: col, through: function (x) { return Object.assign({}, ref, { via: x }); } };
        return ref;
      } });
    }
    var helper = { one: {}, many: {} };
    Object.keys(schema).forEach(function (key) {
      var t = schema[key];
      if (!t || !t[META]) return;
      helper[key] = tableRef(t);
      ["one", "many"].forEach(function (kind) {
        helper[kind][key] = function (cfg) { return { kind: kind, target: t, cfg: cfg || {} }; };
      });
    });
    var all = def.build(helper) || {};
    function refs(v) {
      return (Array.isArray(v) ? v : v ? [v] : []).filter(Boolean).map(function (x) { return x.ref && x.ref[COL] ? x.ref[COL].key : ""; }).filter(Boolean);
    }
    Object.keys(all).forEach(function (tableKey) {
      var from = schema[tableKey] && schema[tableKey][META];
      if (!from) return;
      Object.keys(all[tableKey] || {}).forEach(function (name) {
        var f = all[tableKey][name];
        if (!f || !f.target) return;
        out.push({ name: name, kind: f.kind, from: id(from), to: id(f.target[META]), alias: f.cfg.alias || "",
          fields: refs(f.cfg.from), references: refs(f.cfg.to) });
      });
    });
  }

  // ---- Reading it back -----------------------------------------------------
  function id(meta) { return meta.schema ? meta.schema + "." + meta.name : meta.name; }
  function keys(cols) {
    return (cols || []).map(function (c) { return c && c[COL] ? c[COL].key : ""; }).filter(Boolean);
  }
  function indexColumns(cols) {
    return (cols || []).map(function (c) {
      if (c && c[COL]) return c[COL].key;
      return render(c);
    });
  }
  function cleanConfig(c) {
    if (c === undefined || c === null || typeof c !== "object") return null;
    var out = {};
    Object.keys(c).forEach(function (k) {
      var v = c[k];
      if (v === null || ["string", "number", "boolean"].indexOf(typeof v) >= 0) out[k] = v;
      else if (Array.isArray(v)) out[k] = v.map(String);
    });
    return out;
  }
  function describeColumn(meta, entry) {
    var b = entry.b, refs = [];
    b.refs.forEach(function (r) {
      var col;
      try { col = r.fn(); } catch (_e) { /* reported below */ }
      col = col && col[COL];
      if (!col) {
        warnings.push("Foreign key on " + id(meta) + "." + entry.key + " points at something that is not a column.");
        return;
      }
      refs.push({ table: id(col.table), column: col.key, onDelete: r.actions.onDelete || "", onUpdate: r.actions.onUpdate || "" });
    });
    var def = "";
    if (b.defaultKind === "value") def = render(b.default);
    else if (b.defaultKind === "now") def = "now()";
    else if (b.defaultKind === "random") def = "gen_random_uuid()";
    var enumValues = b.info.enumValues || (b.config && Array.isArray(b.config.enum) ? b.config.enum : null);
    return {
      key: entry.key, name: entry.col.name, explicitName: b.name !== undefined, builder: b.type,
      config: cleanConfig(b.config), sqlType: b.info.sqlType || "", enumName: b.info.enumName || "",
      enumValues: enumValues ? Array.prototype.map.call(enumValues, String) : null,
      notNull: b.notNull, primaryKey: b.primaryKey, unique: b.unique, hasDefault: b.hasDefault,
      default: def, defaultKind: b.defaultKind, onUpdate: b.onUpdate, generated: b.generated, identity: b.identity,
      autoIncrement: b.autoIncrement, dimensions: b.dimensions, references: refs,
    };
  }
  function describeTable(table, exportName) {
    var meta = table[META];
    var out = {
      id: id(meta), name: meta.name, schema: meta.schema, export: exportName, file: meta.file, dialect: meta.dialect,
      rls: meta.rls, columns: meta.columns.map(function (c) { return describeColumn(meta, c); }),
      indexes: [], checks: [], primaryKey: [], foreignKeys: [],
    };
    var extras = [];
    if (typeof meta.extra === "function") {
      try { extras = meta.extra(table) || []; } catch (e) {
        warnings.push("Indexes and keys of " + out.id + " could not be read: " + e);
      }
    }
    if (!Array.isArray(extras)) extras = Object.keys(extras).map(function (k) { return extras[k]; });
    extras.forEach(function (x) {
      var e = x && x[EXTRA];
      if (!e) return;
      if (e.kind === "primaryKey") out.primaryKey = keys(e.columns);
      else if (e.kind === "check") out.checks.push({ name: e.name, expression: render(e.expr) });
      else if (e.kind === "foreignKey") {
        var foreign = (e.config && e.config.foreignColumns) || [];
        var first = foreign[0] && foreign[0][COL];
        if (!first) { warnings.push("A foreignKey() on " + out.id + " has no target column."); return; }
        out.foreignKeys.push({
          name: e.name, columns: keys(e.config.columns), table: id(first.table), references: keys(foreign),
          onDelete: e.onDelete || "", onUpdate: e.onUpdate || "",
        });
      } else {
        out.indexes.push({
          name: e.name, unique: e.kind !== "index", constraint: e.kind === "unique", method: e.method,
          columns: indexColumns(e.columns), where: e.where,
        });
      }
    });
    return out;
  }

  // modules: [[file, exports], ...] in the order the config lists them.
  global.__erdCollect = function (modules) {
    var tables = [], enums = [], rels = [], seen = new Set(), views = [];
    modules.forEach(function (pair) {
      var mod = pair[1];
      Object.keys(mod).forEach(function (name) {
        var v;
        try { v = mod[name]; } catch (_e) { return; }
        if (!v || (typeof v !== "object" && typeof v !== "function") || seen.has(v)) return;
        if (v[META]) { seen.add(v); tables.push(describeTable(v, name)); }
        else if (v[ENUM]) { seen.add(v); enums.push(Object.assign({ export: name }, v[ENUM])); }
        else if (v[VIEW]) { seen.add(v); views.push(v[VIEW].name); }
        else if (v[RELS]) { seen.add(v); rels.push(v[RELS]); }
      });
    });
    // Exports arrive in alphabetical order; put tables in the order they were written.
    var order = new Map();
    allTables.forEach(function (t, i) { order.set(id(t[META]), i); });
    tables.sort(function (a, b) { return order.get(a.id) - order.get(b.id); });
    var relationsOut = [];
    rels.forEach(function (def) {
      try { (def.version === 1 ? relationsV1 : relationsV2)(def, relationsOut); }
      catch (e) { warnings.push("A relations() block could not be read: " + e); }
    });
    return JSON.stringify({ tables: tables, enums: enums, relations: relationsOut, views: views, warnings: warnings });
  };

  global.__erdConfig = function (mod) {
    var c = mod && mod.default !== undefined ? mod.default : mod;
    if (typeof c === "function") c = c();
    c = c || {};
    var schema = c.schema;
    return JSON.stringify({
      schema: (Array.isArray(schema) ? schema : schema ? [schema] : []).map(String),
      dialect: typeof c.dialect === "string" ? c.dialect : "",
      out: typeof c.out === "string" ? c.out : "",
      casing: typeof c.casing === "string" ? c.casing : "",
    });
  };

  // The same config, run with the real environment to find its database.
  global.__erdConnection = function (mod) {
    var c = mod && mod.default !== undefined ? mod.default : mod;
    if (typeof c === "function") c = c();
    c = c || {};
    var credentials = {};
    Object.keys(c.dbCredentials || {}).forEach(function (k) {
      var v = c.dbCredentials[k];
      credentials[k] = v === undefined || v === null || v === false ? "" : typeof v === "object" ? "true" : String(v);
    });
    return JSON.stringify({ dialect: String(c.dialect || ""), driver: String(c.driver || ""), credentials: credentials });
  };

  // ---- Modules -------------------------------------------------------------
  function normalize(parts, absolute) {
    var out = [];
    parts.forEach(function (p) {
      if (!p || p === ".") return;
      if (p === "..") { if (out.length && out[out.length - 1] !== "..") out.pop(); else if (!absolute) out.push(p); }
      else out.push(p);
    });
    return (absolute ? "/" : "") + out.join("/") || (absolute ? "/" : ".");
  }
  var path = {
    sep: "/", delimiter: ":",
    join: function () {
      var s = Array.prototype.slice.call(arguments).filter(Boolean).join("/");
      return normalize(s.split("/"), s[0] === "/");
    },
    resolve: function () {
      var s = "";
      for (var i = arguments.length - 1; i >= 0 && s[0] !== "/"; i--) if (arguments[i]) s = arguments[i] + (s ? "/" + s : "");
      if (s[0] !== "/") s = global.process.cwd() + "/" + s;
      return normalize(s.split("/"), true);
    },
    dirname: function (p) { var i = p.lastIndexOf("/"); return i < 0 ? "." : p.slice(0, i) || "/"; },
    basename: function (p, ext) { var b = p.slice(p.lastIndexOf("/") + 1); return ext && b.endsWith(ext) ? b.slice(0, -ext.length) : b; },
    extname: function (p) { var m = /\.[^./]*$/.exec(p); return m ? m[0] : ""; },
    isAbsolute: function (p) { return p[0] === "/"; },
    normalize: function (p) { return normalize(p.split("/"), p[0] === "/"); },
    relative: function (_a, b) { return b; },
  };
  path.posix = path;

  function URLShim(input, base) {
    var s = String(input), b = base === undefined ? "" : String(base);
    if (!/^[a-z][a-z+.-]*:/i.test(s) && b.indexOf("file://") === 0) {
      s = "file://" + (s[0] === "/" ? s : normalize((path.dirname(b.slice(7)) + "/" + s).split("/"), true) + (/(^|\/)\.?$/.test(s) ? "/" : ""));
    }
    this.href = s;
    var m = /^([a-z][a-z+.-]*:)(?:\/\/([^/?#]*))?([^?#]*)/i.exec(s) || [];
    this.protocol = m[1] || ""; this.host = this.hostname = m[2] || ""; this.pathname = m[3] || "";
    this.search = ""; this.hash = ""; this.searchParams = universal();
  }
  URLShim.prototype.toString = function () { return this.href; };

  // fs and dotenv only do anything while looking for the database: __erdHost is
  // not there when a schema loads.
  function hostModule(name) {
    var host = global.__erdHost;
    if (!host) return null;
    if (name === "fs") {
      var fs = {
        existsSync: function (p) { return host.stat(filePath(p)) !== null; },
        readFileSync: function (p) {
          var text = host.read(filePath(p));
          if (text === null) throw new Error("no such file: " + filePath(p));
          return text;
        },
        readdirSync: function (p) {
          var names = host.list(filePath(p));
          if (names === null) throw new Error("no such folder: " + filePath(p));
          return names;
        },
        statSync: function (p) {
          var s = host.stat(filePath(p));
          if (s === null) throw new Error("no such file: " + filePath(p));
          return {
            mtimeMs: s.modified, mtime: new Date(s.modified), size: s.size,
            isFile: function () { return !s.folder; }, isDirectory: function () { return s.folder; },
          };
        },
      };
      return openModule(fs, universal);
    }
    if (/^(dotenv|@dotenvx\/dotenvx)(\/config)?$/.test(name)) {
      var config = function (o) {
        [].concat(o && o.path || ".env").forEach(function (p) {
          var found = host.env(filePath(p)) || {};
          Object.keys(found).forEach(function (k) {
            if (o && o.override || global.process.env[k] === undefined) global.process.env[k] = found[k];
          });
        });
        return { parsed: global.process.env };
      };
      if (/config$/.test(name)) config();
      return openModule({ config: config }, universal);
    }
    return null;
  }
  function filePath(p) { return path.resolve(String(p && p.href || p).replace(/^file:\/\//, "")); }

  var modules = {};
  global.__erdModule = function (name) {
    if (modules[name]) return modules[name];
    var m = hostModule(name), core = /^drizzle-orm\/([a-z]+)-core$/.exec(name);
    if (m) { /* the real thing */ }
    else if (core && DIALECTS[core[1]]) m = coreModule(core[1]);
    else if (name === "drizzle-orm") {
      m = openModule({
        sql: sql, relations: relations, defineRelations: defineRelations, defineRelationsPart: defineRelations,
        getTableColumns: function (t) {
          var out = {};
          t[META].columns.forEach(function (c) { out[c.key] = c.col; });
          return out;
        },
        getTableName: function (t) { return t[META].name; },
        is: function () { return false; },
      }, function (key) {
        // eq, and, isNull...: only ever printed, as in a partial index's where().
        return function () {
          var args = Array.prototype.slice.call(arguments);
          return makeSQL(function () { return key + "(" + args.map(render).join(", ") + ")"; });
        };
      });
    } else if (name === "drizzle-kit") m = openModule({ defineConfig: function (c) { return c; } }, universal);
    else if (name === "path" || name === "path/posix") m = openModule(path, universal);
    else if (name === "url") {
      m = openModule({
        fileURLToPath: function (u) { return String(u && u.href || u).replace(/^file:\/\//, ""); },
        pathToFileURL: function (p) { return new URLShim("file://" + p); }, URL: URLShim,
      }, universal);
    } else if (name === "process") m = global.process;
    else m = openModule({}, universal);
    if (name !== "process" && !Object.prototype.hasOwnProperty.call(m, "default")) {
      m.default = name === "path" || name === "url" ? m : universal();
    }
    modules[name] = m;
    return m;
  };
  // Swap the stand-in environment, where every variable exists, for the real one.
  global.__erdConnect = function (vars) {
    var said = "";
    global.process.env = vars;
    global.process.exit = function () { throw new Error(said || "the config called process.exit()"); };
    global.console.error = function (text) { said = String(text); };
  };
  global.__erdFile = function (f) { state.file = f; };
  global.__erdInit = function (cwd, casing) {
    state.casing = casing;
    global.process.cwd = function () { return cwd; };
  };

  // ---- Globals a schema or config may touch --------------------------------
  var env = new Proxy({ NODE_ENV: "development" }, {
    get: function (t, k) { return typeof k === "symbol" ? undefined : k in t ? t[k] : ENV_PLACEHOLDER; },
    has: function () { return true; },
  });
  global.process = { env: env, argv: [], platform: "linux", versions: { node: "22.0.0" }, exit: function () {}, on: function () {}, cwd: function () { return "/"; } };
  global.global = global;
  global.URL = URLShim;
  global.console = { log: function () {}, info: function () {}, debug: function () {}, warn: function () {}, error: function () {} };
  ["fetch", "Buffer", "crypto", "setTimeout", "clearTimeout", "setInterval", "clearInterval", "queueMicrotask",
    "structuredClone", "TextEncoder", "TextDecoder", "Bun", "Deno", "performance"].forEach(function (k) {
    if (global[k] === undefined && k !== "Bun" && k !== "Deno") global[k] = universal();
  });
})(globalThis);
