package tjtest

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"
)

const streamWait = 5 * time.Second

type EventStream struct {
	*http.Response
	t      *testing.T
	path   string
	events chan Event
	err    error
	cancel context.CancelFunc
}

type Event struct {
	ID   string
	Name string
	Data string
	t    *testing.T
}

func (c *Client) Stream(path string) *EventStream {
	c.t.Helper()
	ctx, cancel := context.WithCancel(c.t.Context())
	opening := time.AfterFunc(streamWait, cancel)
	fail := func(format string, args ...any) {
		c.t.Helper()
		cancel()
		if !opening.Stop() {
			c.t.Fatalf("GET %s: no response within %s", path, streamWait)
		}
		c.t.Fatalf(format, args...)
	}
	res, err := c.http.Do(c.newRequest(ctx, http.MethodGet, path, nil, "text/event-stream", ""))
	if err != nil {
		fail("tjtest: GET %s: %v", path, err)
	}
	ctype, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || ctype != "text/event-stream" {
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		fail("GET %s: status %d %s, want 200 text/event-stream\n%s", path, res.StatusCode, ctype, body)
	}
	if !opening.Stop() {
		res.Body.Close()
		c.t.Fatalf("GET %s: no response within %s", path, streamWait)
	}
	s := &EventStream{Response: res, t: c.t.T, path: path, events: make(chan Event), cancel: cancel}
	go s.read(ctx)
	c.t.Cleanup(s.Close)
	return s
}

func (s *EventStream) read(ctx context.Context) {
	defer close(s.events)
	r := bufio.NewReader(s.Body)
	var id, name string
	var data []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) {
				s.err = err
			}
			return
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if data != nil {
				e := Event{ID: id, Name: cmp.Or(name, "message"), Data: strings.Join(data, "\n"), t: s.t}
				select {
				case s.events <- e:
				case <-ctx.Done():
					return
				}
			}
			name, data = "", nil
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			id = value
		case "event":
			name = value
		case "data":
			data = append(data, value)
		}
	}
}

func (s *EventStream) Next() Event {
	s.t.Helper()
	select {
	case e, ok := <-s.events:
		if !ok {
			s.t.Fatalf("GET %s: the stream ended (%v), want another event", s.path, cmp.Or(s.err, io.EOF))
		}
		return e
	case <-time.After(streamWait):
		s.t.Fatalf("GET %s: no event within %s", s.path, streamWait)
	}
	return Event{}
}

func (s *EventStream) AssertEnded() {
	s.t.Helper()
	select {
	case e, ok := <-s.events:
		if ok {
			s.t.Fatalf("GET %s: got %q event %s, want the stream to end", s.path, e.Name, e.Data)
		}
		if s.err != nil {
			s.t.Fatalf("GET %s: the stream broke (%v), want the server to end it", s.path, s.err)
		}
	case <-time.After(streamWait):
		s.t.Fatalf("GET %s: the stream did not end within %s", s.path, streamWait)
	}
}

func (s *EventStream) Close() {
	s.cancel()
	s.Body.Close()
}

func (e Event) JSON(v any) {
	e.t.Helper()
	if err := json.Unmarshal([]byte(e.Data), v); err != nil {
		e.t.Fatalf("tjtest: decode %q event: %v\n%s", e.Name, err, e.Data)
	}
}

func (e Event) AssertJSONPath(path string, want any) Event {
	e.t.Helper()
	got, wantJSON, err := jsonPathMatch([]byte(e.Data), path, want)
	if err != nil {
		e.t.Fatalf("%q event: %v\n%s", e.Name, err, e.Data)
	}
	if got != "" {
		e.t.Fatalf("%q event: %s = %s, want %s", e.Name, path, got, wantJSON)
	}
	return e
}
