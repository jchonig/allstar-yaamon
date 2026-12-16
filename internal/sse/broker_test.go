package sse

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSubscribePublish(t *testing.T) {
	b := NewBroker()
	if b.HasSubscribers(1) {
		t.Fatal("new broker has subscribers")
	}
	ch, cancel := b.Subscribe(1)
	if !b.HasSubscribers(1) {
		t.Fatal("HasSubscribers false after Subscribe")
	}
	if b.HasSubscribers(2) {
		t.Fatal("HasSubscribers true for another topic")
	}

	b.Publish(1, []byte("hello"))
	b.Publish(2, []byte("other topic"))
	select {
	case got := <-ch:
		if string(got) != "hello" {
			t.Fatalf("got %q, want hello", got)
		}
	default:
		t.Fatal("no message delivered")
	}
	select {
	case got := <-ch:
		t.Fatalf("unexpected message %q from another topic", got)
	default:
	}

	cancel()
	if b.HasSubscribers(1) {
		t.Fatal("HasSubscribers true after cancel")
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed after cancel")
	}
}

func TestCancelKeepsOtherSubscribers(t *testing.T) {
	b := NewBroker()
	_, cancel1 := b.Subscribe(1)
	ch2, cancel2 := b.Subscribe(1)
	defer cancel2()
	cancel1()
	if !b.HasSubscribers(1) {
		t.Fatal("topic dropped while a subscriber remains")
	}
	b.Publish(1, []byte("x"))
	if got := <-ch2; string(got) != "x" {
		t.Fatalf("got %q, want x", got)
	}
}

func TestPublishDropsWhenBufferFull(t *testing.T) {
	b := NewBroker()
	ch, cancel := b.Subscribe(1)
	defer cancel()
	for i := 0; i < cap(ch)+5; i++ {
		b.Publish(1, []byte("m")) // must not block
	}
	if len(ch) != cap(ch) {
		t.Fatalf("buffered %d messages, want %d", len(ch), cap(ch))
	}
}

// noFlushWriter is a ResponseWriter that does not implement http.Flusher.
type noFlushWriter struct {
	header http.Header
	code   int
	body   strings.Builder
}

func (w *noFlushWriter) Header() http.Header         { return w.header }
func (w *noFlushWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *noFlushWriter) WriteHeader(code int)        { w.code = code }

func TestStreamRequiresFlusher(t *testing.T) {
	b := NewBroker()
	w := &noFlushWriter{header: http.Header{}}
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	b.Stream(w, r, 1)
	if w.code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", w.code)
	}
	if b.HasSubscribers(1) {
		t.Fatal("subscription left behind")
	}
}

func TestStreamSendsInitialAndPublished(t *testing.T) {
	b := NewBroker()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.Stream(w, r, 7, []byte("first"), nil, []byte("second"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control %q", cc)
	}

	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l := sc.Text(); l != "" {
				lines <- l
			}
		}
		close(lines)
	}()

	next := func() string {
		t.Helper()
		select {
		case l := <-lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for an event")
			return ""
		}
	}

	if l := next(); l != "data: first" {
		t.Fatalf("got %q, want data: first", l)
	}
	if l := next(); l != "data: second" {
		t.Fatalf("got %q, want data: second (nil initial payloads are skipped)", l)
	}

	// The handler subscribes before streaming; wait until it has.
	deadline := time.Now().Add(5 * time.Second)
	for !b.HasSubscribers(7) {
		if time.Now().After(deadline) {
			t.Fatal("handler never subscribed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.Publish(7, []byte("live"))
	if l := next(); l != "data: live" {
		t.Fatalf("got %q, want data: live", l)
	}

	// Closing the client unsubscribes the handler.
	cancel()
	deadline = time.Now().Add(5 * time.Second)
	for b.HasSubscribers(7) {
		if time.Now().After(deadline) {
			t.Fatal("subscription not removed after the client left")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamFromReturnsWhenChannelCloses(t *testing.T) {
	b := NewBroker()
	ch, cancel := b.Subscribe(3)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	done := make(chan struct{})
	go func() {
		b.StreamFrom(w, r, ch, []byte("hi"))
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StreamFrom did not return after the channel closed")
	}
	if !strings.Contains(w.Body.String(), "data: hi\n\n") {
		t.Fatalf("body %q missing initial event", w.Body.String())
	}
}

// Publishing while subscribers cancel must never send on a closed channel.
func TestPublishConcurrentWithCancel(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				b.Publish(1, []byte("x"))
			}
		}
	}()
	for i := 0; i < 2000; i++ {
		_, cancel := b.Subscribe(1)
		cancel()
	}
	close(stop)
	wg.Wait()
}
