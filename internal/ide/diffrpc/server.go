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

// Package diffrpc serves the code reviews of a workspace's diffview to
// extensions, as the SDK's diffapi.Service.
package diffrpc

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi/diffrpc"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Reviews is the diffview of a workspace. Its methods may be called from
// any goroutine.
type Reviews interface {
	// Current returns the open review with what the user has written so
	// far; ok is false when no review is open.
	Current(ctx context.Context) (r diffapi.Review, ok bool, err error)
	// Subscribe has fn hear of the reviews until ctx ends, and returns
	// once fn hears every event that follows. fn runs on the goroutine
	// of the workspace's UI, so it must not block.
	Subscribe(ctx context.Context, fn func(diffapi.Event)) error
	// AddComments adds cs to the open review of the repository at root
	// whose head is head, as diffapi.Service.AddComments does.
	AddComments(ctx context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment) ([]error, error)
	// AddAction offers a as cfg describes until ctx ends, and returns
	// once it is offered.
	AddAction(ctx context.Context, cfg diffapi.ActionConfig, a diffapi.Action) error
}

// eventBuffer bounds the events a subscriber has yet to receive. One
// that falls further behind loses its subscription rather than hold up
// the UI or miss an event unknowingly.
const eventBuffer = 1024

// ErrDisconnected fails the reviews handed to an action whose extension
// went away.
var ErrDisconnected = errors.New("the extension that took the review disconnected")

type server struct {
	diffrpc.UnimplementedDiffServer
	r Reviews
}

// RegisterServer registers the Diff gRPC service, which serves r.
func RegisterServer(registrar grpc.ServiceRegistrar, r Reviews) {
	diffrpc.RegisterDiffServer(registrar, &server{r: r})
}

// Current satisfies DiffServer.
func (s *server) Current(ctx context.Context, _ *diffrpc.CurrentRequest) (*diffrpc.CurrentResponse, error) {
	r, ok, err := s.r.Current(ctx)
	if err != nil {
		return nil, toStatus(err)
	}
	if !ok {
		return &diffrpc.CurrentResponse{}, nil
	}
	return &diffrpc.CurrentResponse{Ok: true, Review: diffrpc.ToProtoReview(r)}, nil
}

// Subscribe satisfies DiffServer.
func (s *server) Subscribe(
	_ *diffrpc.SubscribeRequest, stream grpc.ServerStreamingServer[diffrpc.SubscribeResponse],
) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	events := make(chan diffapi.Event, eventBuffer)
	var lagging atomic.Bool
	err := s.r.Subscribe(ctx, func(ev diffapi.Event) {
		select {
		case events <- ev:
		default:
			lagging.Store(true)
			cancel()
		}
	})
	if err != nil {
		return toStatus(err)
	}
	ack := &diffrpc.SubscribeResponse{Message: &diffrpc.SubscribeResponse_Subscribed{Subscribed: &diffrpc.Subscribed{}}}
	if err := stream.Send(ack); err != nil {
		return err
	}
	for {
		select {
		case ev := <-events:
			msg := &diffrpc.SubscribeResponse{Message: &diffrpc.SubscribeResponse_Event{Event: diffrpc.ToProtoEvent(ev)}}
			if err := stream.Send(msg); err != nil {
				return err
			}
		case <-ctx.Done():
			if lagging.Load() {
				return status.Error(codes.ResourceExhausted, "the subscriber fell behind the reviews")
			}
			return toStatus(stream.Context().Err())
		}
	}
}

// AddComments satisfies DiffServer.
func (s *server) AddComments(ctx context.Context, req *diffrpc.AddCommentsRequest) (*diffrpc.AddCommentsResponse, error) {
	root, err := workspaceapi.ParseURI(req.GetRoot())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "review root: %v", err)
	}
	errs, err := s.r.AddComments(ctx, root, req.GetHead(), diffrpc.FromProtoComments(req.GetComments()))
	if errors.Is(err, diffapi.ErrNoReview) {
		return &diffrpc.AddCommentsResponse{NoReview: true}, nil
	}
	if err != nil {
		return nil, toStatus(err)
	}
	return &diffrpc.AddCommentsResponse{Errors: diffrpc.ToProtoErrors(errs)}, nil
}

// RegisterAction satisfies DiffServer. The action is offered until the
// stream ends, which fails the runs still pending.
func (s *server) RegisterAction(
	stream grpc.BidiStreamingServer[diffrpc.ActionClientMessage, diffrpc.ActionServerMessage],
) error {
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	reg := msg.GetRegister()
	if reg == nil || strings.TrimSpace(reg.GetLabel()) == "" {
		return status.Error(codes.InvalidArgument, "register an action with a label first")
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	p := &peer{stream: stream, pending: make(map[uint64]chan result)}
	defer p.fail()
	if err := s.r.AddAction(ctx, diffapi.ActionConfig{Label: reg.GetLabel(), Submit: reg.GetSubmit()}, p); err != nil {
		return toStatus(err)
	}
	ack := &diffrpc.ActionServerMessage{Message: &diffrpc.ActionServerMessage_Registered{Registered: &diffrpc.Registered{}}}
	if err := p.send(ack); err != nil {
		return err
	}
	return p.receive()
}

// peer is the action of the extension at the other end of stream: it
// sends the reviews it runs on, and matches the results that come back to
// them by their ID.
type peer struct {
	stream grpc.BidiStreamingServer[diffrpc.ActionClientMessage, diffrpc.ActionServerMessage]
	sendMu sync.Mutex

	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan result
	gone    bool
}

type result struct {
	res diffapi.Result
	err error
}

// Run satisfies diffapi.Action.
func (p *peer) Run(ctx context.Context, r diffapi.Review) (diffapi.Result, error) {
	p.mu.Lock()
	if p.gone {
		p.mu.Unlock()
		return diffapi.Result{}, ErrDisconnected
	}
	p.next++
	id := p.next
	ch := make(chan result, 1)
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()
	run := &diffrpc.ActionServerMessage{Message: &diffrpc.ActionServerMessage_Run{
		Run: &diffrpc.Run{Id: id, Review: diffrpc.ToProtoReview(r)},
	}}
	if err := p.send(run); err != nil {
		return diffapi.Result{}, ErrDisconnected
	}
	select {
	case res := <-ch:
		return res.res, res.err
	case <-ctx.Done():
		return diffapi.Result{}, ctx.Err()
	}
}

func (p *peer) send(msg *diffrpc.ActionServerMessage) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	return p.stream.Send(msg)
}

// receive hands the results of the extension to the runs pending, until
// the stream ends.
func (p *peer) receive() error {
	for {
		msg, err := p.stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		r := msg.GetResult()
		if r == nil {
			continue
		}
		res, err := diffrpc.FromProtoResult(r)
		p.mu.Lock()
		ch, ok := p.pending[r.GetId()]
		delete(p.pending, r.GetId())
		p.mu.Unlock()
		if ok {
			ch <- result{res: res, err: err}
		}
	}
}

// fail fails the runs pending, and those asked of it from now on.
func (p *peer) fail() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone = true
	for id, ch := range p.pending {
		select {
		case ch <- result{err: ErrDisconnected}:
		default:
		}
		delete(p.pending, id)
	}
}

func toStatus(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	default:
		return status.Error(codes.Unavailable, err.Error())
	}
}
