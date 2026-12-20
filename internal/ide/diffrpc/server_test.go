// Copyright (C) 2017-2026 The Rune Authors
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at
// your option) any later version.
//
// This program is distributed in the hope that it will be useful, but
// WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU
// General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package diffrpc

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi/diffrpc"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"unstable.build/rune/internal/debug"
)

const testTimeout = 5 * time.Second

// fakeReviews is a diffview whose open review is current, and which
// tells removed of the sinks and the subscriptions that end.
type fakeReviews struct {
	mu      sync.Mutex
	current diffapi.Review
	ok      bool
	subs    map[int]func(diffapi.Event)
	sinks   map[string]diffapi.Sink
	lastID  int
	removed chan string
}

func newFakeReviews() *fakeReviews {
	return &fakeReviews{
		subs:    map[int]func(diffapi.Event){},
		sinks:   map[string]diffapi.Sink{},
		removed: make(chan string, 16),
	}
}

func (f *fakeReviews) Current(context.Context) (diffapi.Review, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current, f.ok, nil
}

func (f *fakeReviews) Subscribe(ctx context.Context, fn func(diffapi.Event)) error {
	f.mu.Lock()
	f.lastID++
	id := f.lastID
	f.subs[id] = fn
	f.mu.Unlock()
	go debug.CapturePanicReport(func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.subs, id)
		f.mu.Unlock()
		f.removed <- "subscription"
	})
	return nil
}

func (f *fakeReviews) publish(ev diffapi.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fn := range f.subs {
		fn(ev)
	}
}

func (f *fakeReviews) AddSink(ctx context.Context, label string, s diffapi.Sink) error {
	f.mu.Lock()
	f.sinks[label] = s
	f.mu.Unlock()
	go debug.CapturePanicReport(func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.sinks, label)
		f.mu.Unlock()
		f.removed <- label
	})
	return nil
}

func (f *fakeReviews) sink(t *testing.T, label string) diffapi.Sink {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sinks[label]
	require.True(t, ok, "%s is offered", label)
	return s
}

func (f *fakeReviews) waitRemoved(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-f.removed:
		assert.Equal(t, want, got)
	case <-time.After(testTimeout):
		t.Fatalf("%s was not removed", want)
	}
}

func serve(t *testing.T, r Reviews) *diffrpc.Client {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	RegisterServer(srv, r)
	go debug.CapturePanicReport(func() { _ = srv.Serve(lis) })
	t.Cleanup(srv.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cc.Close() })
	return diffrpc.NewClient(cc)
}

func testReview(t *testing.T, summary string) diffapi.Review {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	return diffapi.Review{
		Title: "main → working tree · repo", Root: root, Base: "abc123", Summary: summary,
		Comments: []diffapi.Comment{
			{
				Path: "a.go", File: true, Body: "Split it.",
				Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
			},
			{
				Path:  "a.go",
				Start: diffapi.Position{Side: diffapi.SideOld, Line: 9}, End: diffapi.Position{Side: diffapi.SideNew, Line: 9},
				Body: "Why?", Quote: []string{"-a", "+b"}, Outdated: true,
			},
		},
	}
}

func TestCurrent(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{name: "no review"},
		{name: "a review", ok: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviews := newFakeReviews()
			var want diffapi.Review
			if tt.ok {
				want = testReview(t, "Mostly good")
				reviews.current, reviews.ok = want, true
			}
			got, ok, err := serve(t, reviews).Current(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, want, got)
		})
	}
}

// eventRecorder hands the events it handles to events.
type eventRecorder struct{ events chan diffapi.Event }

func (r eventRecorder) Handle(_ context.Context, ev diffapi.Event) { r.events <- ev }

func TestSubscribe(t *testing.T) {
	reviews := newFakeReviews()
	client := serve(t, reviews)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := eventRecorder{events: make(chan diffapi.Event, 3)}
	require.NoError(t, client.Subscribe(ctx, rec))

	want := []diffapi.Event{
		{Type: diffapi.EventOpen, Review: testReview(t, "")},
		{Type: diffapi.EventChange, Review: testReview(t, "Mostly good")},
		{Type: diffapi.EventClose, Review: testReview(t, "Mostly good")},
	}
	for _, ev := range want {
		reviews.publish(ev)
	}
	var got []diffapi.Event
	for range want {
		select {
		case ev := <-rec.events:
			got = append(got, ev)
		case <-time.After(testTimeout):
			t.Fatalf("got only %d events", len(got))
		}
	}
	assert.Equal(t, want, got)

	cancel()
	reviews.waitRemoved(t, "subscription")
}

// testSink answers the reviews submitted to it with res and err, once
// release is closed when it is set.
type testSink struct {
	res     diffapi.Result
	err     error
	got     chan diffapi.Review
	release chan struct{}
}

func (s *testSink) Submit(ctx context.Context, r diffapi.Review) (diffapi.Result, error) {
	s.got <- r
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	}
	return s.res, s.err
}

func TestRegisterSink(t *testing.T) {
	tests := []struct {
		name    string
		sink    *testSink
		want    diffapi.Result
		wantErr string
	}{
		{
			name: "a result",
			sink: &testSink{res: diffapi.Result{Message: "Draft PR created.", URL: "https://github.com/acme/rune/pull/7"}},
			want: diffapi.Result{Message: "Draft PR created.", URL: "https://github.com/acme/rune/pull/7"},
		},
		{
			name:    "an error",
			sink:    &testSink{err: errors.New("Open an agent chat to send it the review")},
			wantErr: "Open an agent chat to send it the review",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviews := newFakeReviews()
			client := serve(t, reviews)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tt.sink.got = make(chan diffapi.Review, 1)
			require.NoError(t, client.RegisterSink(ctx, diffapi.SinkConfig{Label: "Send to agent"}, tt.sink))

			review := testReview(t, "Mostly good")
			res, err := reviews.sink(t, "Send to agent").Submit(context.Background(), review)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, res)
			assert.Equal(t, review, <-tt.sink.got, "the extension gets the review as it was submitted")

			cancel()
			reviews.waitRemoved(t, "Send to agent")
		})
	}
}

func TestRegisterSinkDisconnectFailsThePendingReviews(t *testing.T) {
	reviews := newFakeReviews()
	client := serve(t, reviews)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &testSink{got: make(chan diffapi.Review, 1), release: make(chan struct{})}
	defer close(sink.release)
	require.NoError(t, client.RegisterSink(ctx, diffapi.SinkConfig{Label: "Send to agent"}, sink))
	host := reviews.sink(t, "Send to agent")

	done := make(chan error, 1)
	go debug.CapturePanicReport(func() {
		_, err := host.Submit(context.Background(), testReview(t, ""))
		done <- err
	})
	select {
	case <-sink.got:
	case <-time.After(testTimeout):
		t.Fatal("the extension did not get the review")
	}
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrDisconnected)
	case <-time.After(testTimeout):
		t.Fatal("the review submitted is still pending")
	}
	reviews.waitRemoved(t, "Send to agent")
	_, err := host.Submit(context.Background(), testReview(t, ""))
	assert.ErrorIs(t, err, ErrDisconnected, "the sink takes no review once its extension is gone")
}

func TestRegisterSinkWithoutALabel(t *testing.T) {
	err := serve(t, newFakeReviews()).RegisterSink(context.Background(), diffapi.SinkConfig{}, &testSink{})
	assert.ErrorContains(t, err, "register a sink with a label first")
}
