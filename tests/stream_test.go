package tests

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/oldani/tj"
	"github.com/oldani/tj/api"
	"github.com/oldani/tj/middleware"
	"github.com/oldani/tj/tjtest"
)

var errFeedBroken = errors.New("feed broke")

func TestStreamFraming(t *testing.T) {
	var badName, badID error
	b := serveHandler(t, http.MethodGet, "/feed", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			badName = s.Send(api.Event{Name: "order\nevent: spoofed"})
			badID = s.Send(api.Event{ID: "1\r2"})
			if err := s.Send(api.Event{ID: "7", Name: "order", Data: map[string]any{"id": 7}, Retry: 1500 * time.Millisecond}); err != nil {
				return err
			}
			if err := s.Send(api.Event{Data: jsontext.Value("{\n  \"note\": \"a\\nb\"\n}")}); err != nil {
				return err
			}
			return s.Send(api.Event{Data: []string(nil)})
		})
	})
	w := b.get("/feed")
	want := "id: 7\nevent: order\nretry: 1500\ndata: {\"id\":7}\n\n" +
		"data: {\"note\":\"a\\nb\"}\n\n" +
		"data: []\n\n"
	if w.Code != http.StatusOK || w.Body.String() != want {
		t.Fatalf("got %d\n%s\nwant\n%s", w.Code, w.Body, want)
	}
	for k, v := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-cache", "X-Accel-Buffering": "no"} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if badName == nil || badID == nil {
		t.Errorf("a line break in the name (%v) or ID (%v) was sent", badName, badID)
	}
}

func TestStreamCleansUpAfterPanic(t *testing.T) {
	var stream *api.EventStream
	b := serveBare(t, func(_ context.Context, r *api.Router) {
		r.Use(middleware.Recover)
		r.GET("/feed", func(*gin.Context) api.Response {
			return api.Stream(func(s *api.EventStream) error {
				stream = s
				panic("feed exploded")
			})
		})
	})
	b.get("/feed")
	if stream == nil || stream.Err() == nil {
		t.Fatal("the stream outlived the panic that ended its handler")
	}
	if !strings.Contains(b.Logs(), "feed exploded") {
		t.Fatalf("panic not logged:\n%s", b.Logs())
	}
}

func TestStreamHeartbeatsBetweenEvents(t *testing.T) {
	b := serveBareWith(t, func(s *tj.Settings) { s.StreamHeartbeat = time.Microsecond }, func(_ context.Context, r *api.Router) {
		r.GET("/feed", func(*gin.Context) api.Response {
			return api.Stream(func(s *api.EventStream) error {
				for i := range 20 {
					if err := s.Send(api.Event{Data: i}); err != nil {
						return err
					}
					time.Sleep(100 * time.Microsecond)
				}
				return nil
			})
		})
	})
	body := b.get("/feed").Body.String()
	var want strings.Builder
	for i := range 20 {
		want.WriteString("data: " + strconv.Itoa(i) + "\n\n")
	}
	if got := strings.ReplaceAll(body, ":\n\n", ""); got != want.String() {
		t.Fatalf("events interleaved with heartbeats:\n%q", body)
	}
	if !strings.Contains(body, ":\n\n") {
		t.Fatal("no heartbeats with a 1µs interval")
	}
}

type brokenFlush struct {
	*httptest.ResponseRecorder
	flushes int
}

func (w *brokenFlush) FlushError() error {
	if w.flushes == 0 {
		return errors.New("connection reset by peer")
	}
	w.flushes--
	return nil
}

func TestStreamStopsWhenFlushFails(t *testing.T) {
	var called bool
	var sendErr error
	var stream *api.EventStream
	b := serveHandler(t, http.MethodGet, "/feed", func(*gin.Context) api.Response {
		return api.Stream(func(s *api.EventStream) error {
			called, stream = true, s
			sendErr = s.Send(api.Event{Name: "tick"})
			return sendErr
		})
	})
	serve := func(flushes int) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/feed", nil)
		b.h.ServeHTTP(&brokenFlush{httptest.NewRecorder(), flushes}, req)
	}

	serve(0)
	if called {
		t.Fatal("the handler ran although the stream never opened")
	}
	serve(1)
	if sendErr == nil || stream.Err() == nil {
		t.Fatalf("Send = %v after a failed flush, want an error and the stream ended", sendErr)
	}
	if strings.Contains(b.Logs(), "stream error") {
		t.Fatalf("a client that went away was logged as a failure:\n%s", b.Logs())
	}
}

func TestStreamSendsEvents(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	s := tt.Client.Stream("/api/feed?n=3")
	for i := 1; i <= 3; i++ {
		e := s.Next().AssertJSONPath("n", i).AssertJSONPath("greeting", "hello")
		if e.ID != strconv.Itoa(i) || e.Name != "tick" {
			t.Fatalf("event %d: id %q name %q", i, e.ID, e.Name)
		}
	}
	s.AssertEnded()
	tt.AssertNothingReported()
}

func TestStreamErrorIsReported(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	s := tt.Client.Stream("/api/feed/broken")
	if e := s.Next(); e.Data != "null" {
		t.Fatalf("data = %s, want null", e.Data)
	}
	s.AssertEnded()
	tt.AssertReported(errFeedBroken)
}

func TestStreamSeesTheUser(t *testing.T) {
	t.Parallel()
	tt := tjtest.New(t)
	tt.Client.Get("/api/me/feed").AssertStatus(http.StatusUnauthorized)
	id := tt.CreateUser("ada@example.com", "correct horse")
	tt.Client.LoginAs(id).Stream("/api/me/feed").Next().AssertJSONPath("id", id.String())
}

func TestStreamHeartbeatsAndEndsOnShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("DATABASE_URL", "postgres://tj@127.0.0.1:1/tj")
	t.Setenv("ALLOWED_HOSTS", "*")
	dir := t.TempDir()

	ended := make(chan error, 1)
	app := tj.New(func(tj.Mode) bareSettings {
		s := bareSettings{tj.Defaults()}
		s.StoragePath = dir
		s.StreamHeartbeat = 30 * time.Millisecond
		s.ShutdownTimeout = 10 * time.Second
		return s
	}).Routes(func(_ context.Context, r *api.Router) {
		r.GET("/feed", func(*gin.Context) api.Response {
			return api.Stream(func(s *api.EventStream) error {
				if err := s.Send(api.Event{Name: "ready"}); err != nil {
					return err
				}
				<-s.Done()
				ended <- context.Cause(s)
				return nil
			})
		})
	})

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	served := make(chan error, 1)
	go func() { served <- app.Command().Run(ctx, []string{"app", "serve", "--addr", "127.0.0.1:" + port}) }()

	start := time.Now()
	for conn, err := net.Dial("tcp", "127.0.0.1:"+port); ; conn, err = net.Dial("tcp", "127.0.0.1:"+port) {
		if err == nil {
			conn.Close()
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("serve never listened: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	res, err := http.Get("http://127.0.0.1:" + port + "/feed")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := make(chan string)
	go readLines(bufio.NewReader(res.Body), lines)
	if line := <-lines; line != "event: ready" {
		t.Fatalf("first line %q, want the ready event", line)
	}
	beats := 0
	for timeout := time.After(time.Second); beats < 3; {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the stream ended after %d heartbeats", beats)
			}
			if line == ":" {
				beats++
			}
		case <-timeout:
			t.Fatalf("%d heartbeats in 1s, want one every 30ms", beats)
		}
	}

	start = time.Now()
	stop()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("the stream ended without a cause")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not end the stream")
	}
	for range lines {
	}
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("shutdown took %s, want the stream to end without waiting out ShutdownTimeout", took)
	}
}

func readLines(r *bufio.Reader, lines chan<- string) {
	defer close(lines)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		lines <- strings.TrimSuffix(line, "\n")
	}
}
