package schema

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema/internal/sandbox"
)

// Connection is the database a config points at. It holds secrets: show Label
// from the database package, never this.
type Connection struct {
	Dialect string
	Driver  string
	URL     string
	Token   string // Turso's, which is kept apart from the URL
	Dir     string // what a relative file path is relative to
}

// String keeps the secrets out of anything that prints a Connection.
func (c Connection) String() string { return c.Dialect + " connection" }

// ErrNoCredentials means the config does not say where the database is.
var ErrNoCredentials = errors.New("this Drizzle config has no dbCredentials")

// FindConnection runs a config with the real environment, plus the .env files
// beside it, and returns the database it names.
func FindConnection(configPath string) (Connection, error) {
	dir := filepath.Dir(configPath)
	env := map[string]string{}
	// Read the least important first: a variable that is really set beats .env.local, which beats .env.
	for _, name := range []string{".env", ".env.local"} {
		maps.Copy(env, readEnv(filepath.Join(dir, name)))
	}
	for _, pair := range os.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		env[name] = value
	}
	out := Connection{Dir: dir}
	result, err := sandbox.Connection(configPath, nil, sandbox.Host{Env: env, ReadEnv: readEnv})
	if err != nil {
		return out, err
	}
	var config struct {
		Dialect, Driver string
		Credentials     map[string]string
	}
	if err := json.Unmarshal([]byte(result.JSON), &config); err != nil {
		return out, err
	}
	c := config.Credentials
	out.Dialect, out.Driver, out.URL, out.Token = config.Dialect, config.Driver, c["url"], c["authToken"]
	if out.URL == "" && c["host"] != "" {
		out.URL = hostURL(config.Dialect, c)
	}
	if out.URL == "" && dialectFamily(config.Dialect) == "sqlite" {
		out.URL = localD1(dir) // wrangler keeps a local copy of a D1 database in a file
	}
	if out.URL == "" {
		return out, ErrNoCredentials
	}
	return out, nil
}

func hostURL(dialect string, c map[string]string) string {
	scheme, port := "postgresql", "5432"
	if dialectFamily(dialect) == "mysql" {
		scheme, port = "mysql", "3306"
	}
	u := url.URL{Scheme: scheme, Host: c["host"] + ":" + cmp.Or(c["port"], port), Path: "/" + c["database"]}
	if c["user"] != "" {
		u.User = url.UserPassword(c["user"], c["password"])
	}
	switch ssl := c["ssl"]; {
	case ssl == "true":
		u.RawQuery = "sslmode=require"
	case ssl != "":
		u.RawQuery = "sslmode=" + url.QueryEscape(ssl)
	}
	return u.String()
}

// localD1 finds the newest database wrangler made, or returns "".
func localD1(dir string) string {
	found, _ := filepath.Glob(filepath.Join(dir, ".wrangler/state/v3/d1/miniflare-D1DatabaseObject/*.sqlite"))
	var newest string
	var at int64
	for _, path := range found {
		if info, err := os.Stat(path); err == nil && filepath.Base(path) != "metadata.sqlite" && info.ModTime().UnixNano() > at {
			newest, at = path, info.ModTime().UnixNano()
		}
	}
	return newest
}

var envLine = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?([\w.-]+)[ \t]*=[ \t]*("(?:\\.|[^"\\])*"|'[^']*'|[^\r\n]*)`)

// readEnv parses a .env file, or returns nil when there is none.
func readEnv(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, m := range envLine.FindAllStringSubmatch(string(data), -1) {
		value := m[2]
		switch {
		case strings.HasPrefix(value, `"`) && len(value) > 1 && strings.HasSuffix(value, `"`):
			value = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(value[1 : len(value)-1])
		case strings.HasPrefix(value, "'") && len(value) > 1 && strings.HasSuffix(value, "'"):
			value = value[1 : len(value)-1]
		default:
			value, _, _ = strings.Cut(value, " #") // a comment after the value
			value = strings.TrimSpace(value)
		}
		out[m[1]] = value
	}
	return out
}

// ConnectionFor makes a connection from a URL someone typed.
func (p *Project) ConnectionFor(raw string) (Connection, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Connection{}, fmt.Errorf("give a database URL or the path of a SQLite file")
	}
	return Connection{Dialect: p.Dialect, URL: raw, Dir: p.Dir}, nil
}
