package database

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// tursoEngine speaks Turso's HTTP protocol, called Hrana. A stream is a session
// on the server; its "baton" is what the next request carries to continue it.
type tursoEngine struct {
	url, token string
	client     *http.Client
}

func openTurso(raw, token string) engine {
	for from, to := range map[string]string{"libsql://": "https://", "wss://": "https://", "ws://": "http://"} {
		if rest, ok := strings.CutPrefix(raw, from); ok {
			raw = to + rest
		}
	}
	raw, query, _ := strings.Cut(raw, "?")
	if at := strings.Index(query, "authToken="); at >= 0 && token == "" {
		token, _, _ = strings.Cut(query[at+len("authToken="):], "&")
	}
	return &tursoEngine{strings.TrimSuffix(raw, "/"), token, &http.Client{Timeout: time.Minute}}
}

func (e *tursoEngine) close() { e.client.CloseIdleConnections() }

type hranaValue struct {
	Type   string `json:"type"`
	Value  any    `json:"value,omitempty"`
	Base64 string `json:"base64,omitempty"`
}

type hranaStatement struct {
	SQL      string       `json:"sql"`
	Args     []hranaValue `json:"args,omitempty"`
	WantRows bool         `json:"want_rows"`
}

type hranaRequest struct {
	Type string          `json:"type"`
	Stmt *hranaStatement `json:"stmt,omitempty"`
}

type tursoStream struct {
	engine *tursoEngine
	url    string
	baton  *string
}

func (e *tursoEngine) stream() *tursoStream { return &tursoStream{engine: e, url: e.url} }

func (s *tursoStream) send(ctx context.Context, limit int, requests ...hranaRequest) (*Result, error) {
	body, err := json.Marshal(map[string]any{"baton": s.baton, "requests": requests})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/v2/pipeline", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("the Turso URL should look like libsql://name-org.turso.io")
	}
	request.Header.Set("Content-Type", "application/json")
	if s.engine.token != "" {
		request.Header.Set("Authorization", "Bearer "+s.engine.token)
	}
	started := time.Now()
	response, err := s.engine.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(response.Body, 300))
		return nil, fmt.Errorf("Turso answered %s: %s", response.Status, strings.TrimSpace(string(text)))
	}
	var answer struct {
		Baton   *string `json:"baton"`
		BaseURL *string `json:"base_url"`
		Results []struct {
			Type  string
			Error struct{ Message string }

			Response struct {
				Result struct {
					Cols []struct {
						Name string
						Kind string `json:"decltype"`
					}
					Rows     [][]hranaValue
					Affected int64 `json:"affected_row_count"`
				}
			}
		}
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("could not read Turso's answer: %w", err)
	}
	s.baton = answer.Baton
	if answer.BaseURL != nil && *answer.BaseURL != "" {
		s.url = strings.TrimSuffix(*answer.BaseURL, "/")
	}
	for _, r := range answer.Results {
		if r.Type == "error" {
			return nil, errors.New(r.Error.Message)
		}
	}
	if len(answer.Results) == 0 {
		return nil, errors.New("Turso sent no result")
	}
	got := answer.Results[0].Response.Result
	out := &Result{Affected: got.Affected, Took: time.Since(started)}
	for _, c := range got.Cols {
		out.Columns = append(out.Columns, Column{Name: c.Name, Type: strings.ToLower(c.Kind)})
	}
	for _, cells := range got.Rows {
		if len(out.Rows) == limit {
			out.More = true
			break
		}
		row := make([]Value, len(cells))
		for i, cell := range cells {
			row[i] = cell.read()
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func (v hranaValue) read() Value {
	switch v.Type {
	case "null":
		return Value{Null: true}
	case "blob":
		data, _ := base64.RawStdEncoding.DecodeString(strings.TrimRight(v.Base64, "="))
		return binary(data)
	}
	if number, ok := v.Value.(float64); ok { // integers arrive as strings, to keep all 64 bits
		return Value{Text: strconv.FormatFloat(number, 'g', -1, 64)}
	}
	return Value{Text: fmt.Sprint(v.Value)}
}

func execute(sql string, args []any) hranaRequest {
	statement := &hranaStatement{SQL: sql, WantRows: true}
	for _, arg := range args {
		if arg == nil {
			statement.Args = append(statement.Args, hranaValue{Type: "null"})
		} else {
			statement.Args = append(statement.Args, hranaValue{Type: "text", Value: fmt.Sprint(arg)})
		}
	}
	return hranaRequest{Type: "execute", Stmt: statement}
}

var closeStream = hranaRequest{Type: "close"}

func (e *tursoEngine) query(ctx context.Context, _ bool, limit int, sql string, args ...any) (*Result, error) {
	return e.stream().send(ctx, limit, execute(sql, args), closeStream)
}

func (e *tursoEngine) transact(ctx context.Context, fn func(func(string, ...any) (int64, error)) error) error {
	s := e.stream()
	if _, err := s.send(ctx, 0, execute("BEGIN IMMEDIATE", nil)); err != nil {
		return err
	}
	err := fn(func(sql string, args ...any) (int64, error) {
		result, err := s.send(ctx, 0, execute(sql, args))
		if err != nil {
			return 0, err
		}
		return result.Affected, nil
	})
	if err != nil {
		_, _ = s.send(context.WithoutCancel(ctx), 0, execute("ROLLBACK", nil), closeStream)
		return err
	}
	_, err = s.send(ctx, 0, execute("COMMIT", nil), closeStream)
	return err
}

func (e *tursoEngine) script(ctx context.Context, limit int, statements []string) ([]*Result, error) {
	s := e.stream()
	defer func() {
		if s.baton != nil { // closing the stream rolls back a transaction left open
			_, _ = s.send(context.WithoutCancel(ctx), 0, closeStream)
		}
	}()
	var out []*Result
	for _, statement := range statements {
		result, err := s.send(ctx, limit, execute(statement, nil))
		if err != nil {
			return out, scriptError(err, len(out), len(statements))
		}
		out = append(out, result)
	}
	return out, nil
}
