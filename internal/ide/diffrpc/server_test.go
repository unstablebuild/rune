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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"unstable.build/rune/internal/debug"
)

const testTimeout = 5 * time.Second

// fakeReviews is a diffview whose open review is current, and which
// tells removed of the actions and the subscriptions that end.
type fakeReviews struct {
	mu      sync.Mutex
	current diffapi.Review
	ok      bool
	subs    map[int]func(diffapi.Event)
	actions map[string]offered
	lastID  int
	removed chan string
	// added holds the comments AddComments got, which it answers with
	// errs and err.
	added []diffapi.Comment
	errs  []error
	err   error
}

func newFakeReviews() *fakeReviews {
	return &fakeReviews{
		subs:    map[int]func(diffapi.Event){},
		actions: map[string]offered{},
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

func (f *fakeReviews) AddComments(
	_ context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment,
) ([]error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if !f.ok || root != f.current.Root || head != f.current.Head {
		return nil, diffapi.ErrNoReview
	}
	f.added = append(f.added, cs...)
	return f.errs, nil
}

// offered is an action AddAction offers, as it was offered.
type offered struct {
	cfg    diffapi.ActionConfig
	action diffapi.Action
}

func (f *fakeReviews) AddAction(ctx context.Context, cfg diffapi.ActionConfig, a diffapi.Action) error {
	f.mu.Lock()
	f.actions[cfg.Label] = offered{cfg: cfg, action: a}
	f.mu.Unlock()
	go debug.CapturePanicReport(func() {
		<-ctx.Done()
		f.mu.Lock()
		delete(f.actions, cfg.Label)
		f.mu.Unlock()
		f.removed <- cfg.Label
	})
	return nil
}

func (f *fakeReviews) action(t *testing.T, label string) offered {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.actions[label]
	require.True(t, ok, "%s is offered", label)
	return a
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

func TestAddComments(t *testing.T) {
	open := testReview(t, "")
	comments := []diffapi.Comment{
		{Path: "a.go", Author: "Agent", File: true, Body: "Split it."},
		{
			Path: "x.go", Author: "Agent", Body: "Where?",
			Start: diffapi.Position{Side: diffapi.SideNew, Line: 1}, End: diffapi.Position{Side: diffapi.SideNew, Line: 1},
		},
	}
	tests := []struct {
		name     string
		ok       bool
		head     string
		errs     []error
		err      error
		wantErrs []error
		wantErr  error
		wantCode codes.Code
	}{
		{
			name: "added and refused", ok: true,
			errs:     []error{nil, errors.New("x.go is not in the review")},
			wantErrs: []error{nil, errors.New("x.go is not in the review")},
		},
		{name: "no review", wantErr: diffapi.ErrNoReview},
		{name: "another head", ok: true, head: "def456", wantErr: diffapi.ErrNoReview},
		{name: "the workspace closed", ok: true, err: errors.New("the workspace closed"), wantCode: codes.Unavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviews := newFakeReviews()
			reviews.current, reviews.ok, reviews.errs, reviews.err = open, tt.ok, tt.errs, tt.err
			errs, err := serve(t, reviews).AddComments(context.Background(), open.Root, tt.head, comments)
			if tt.wantCode != codes.OK {
				assert.Equal(t, tt.wantCode, status.Code(err))
				return
			}
			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantErrs, errs)
			if tt.wantErr == nil {
				assert.Equal(t, comments, reviews.added, "the comments arrive as the extension sent them")
			}
		})
	}
}

// testAction answers its runs with res and err, once release is closed
// when it is set, even after the run's context ends, so that a run can
// outlive the stream.
type testAction struct {
	res     diffapi.Result
	err     error
	got     chan diffapi.Review
	release chan struct{}
}

func (a *testAction) Run(_ context.Context, r diffapi.Review) (diffapi.Result, error) {
	a.got <- r
	if a.release != nil {
		<-a.release
	}
	return a.res, a.err
}

func TestRegisterAction(t *testing.T) {
	tests := []struct {
		name    string
		cfg     diffapi.ActionConfig
		action  *testAction
		want    diffapi.Result
		wantErr string
	}{
		{
			name:   "a button",
			cfg:    diffapi.ActionConfig{Label: "Ask agent"},
			action: &testAction{res: diffapi.Result{Message: "The agent is reviewing it in a new chat."}},
			want:   diffapi.Result{Message: "The agent is reviewing it in a new chat."},
		},
		{
			name:   "a destination",
			cfg:    diffapi.ActionConfig{Label: "File a ticket", Submit: true},
			action: &testAction{res: diffapi.Result{Message: "Ticket filed.", URL: "https://example.com/t/7"}},
			want:   diffapi.Result{Message: "Ticket filed.", URL: "https://example.com/t/7"},
		},
		{
			name:    "an error",
			cfg:     diffapi.ActionConfig{Label: "Ask agent"},
			action:  &testAction{err: errors.New("review_agent: no agent skill named rev")},
			wantErr: "review_agent: no agent skill named rev",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviews := newFakeReviews()
			client := serve(t, reviews)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tt.action.got = make(chan diffapi.Review, 1)
			require.NoError(t, client.RegisterAction(ctx, tt.cfg, tt.action))

			review := testReview(t, "Mostly good")
			host := reviews.action(t, tt.cfg.Label)
			assert.Equal(t, tt.cfg, host.cfg)
			res, err := host.action.Run(context.Background(), review)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, res)
			assert.Equal(t, review, <-tt.action.got, "the extension gets the review as it is")

			cancel()
			reviews.waitRemoved(t, tt.cfg.Label)
			_, err = host.action.Run(context.Background(), review)
			assert.ErrorIs(t, err, ErrDisconnected, "the action runs no more once its extension is gone")
		})
	}
}

func TestRegisterActionDisconnectFailsThePendingRuns(t *testing.T) {
	reviews := newFakeReviews()
	client := serve(t, reviews)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	action := &testAction{got: make(chan diffapi.Review, 1), release: make(chan struct{})}
	defer close(action.release)
	require.NoError(t, client.RegisterAction(ctx, diffapi.ActionConfig{Label: "Send to agent", Submit: true}, action))
	host := reviews.action(t, "Send to agent").action

	done := make(chan error, 1)
	go debug.CapturePanicReport(func() {
		_, err := host.Run(context.Background(), testReview(t, ""))
		done <- err
	})
	select {
	case <-action.got:
	case <-time.After(testTimeout):
		t.Fatal("the extension did not get the review")
	}
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrDisconnected)
	case <-time.After(testTimeout):
		t.Fatal("the run is still pending")
	}
	reviews.waitRemoved(t, "Send to agent")
}

func TestRegisterActionWithoutALabel(t *testing.T) {
	err := serve(t, newFakeReviews()).RegisterAction(context.Background(), diffapi.ActionConfig{}, &testAction{})
	assert.ErrorContains(t, err, "register an action with a label first")
}
