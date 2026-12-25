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

package handlerrpc

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/handler/handlerrpc"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/term/termrpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/handlerrpc/handlerrpctest"
	"unstable.build/rune/internal/handler/handlertest"
)

const testTimeout = 5 * time.Second

type fakeExtension struct {
	t         *testing.T
	ctx       context.Context
	sent      chan *handlerrpc.ServerMessage
	recv      chan *handlerrpctest.TestMessage
	published chan term.Event
	closeOnce sync.Once
}

func (f *fakeExtension) SetHeader(metadata.MD) error  { return nil }
func (f *fakeExtension) SendHeader(metadata.MD) error { return nil }
func (f *fakeExtension) SetTrailer(metadata.MD)       {}
func (f *fakeExtension) Context() context.Context     { return f.ctx }

func (f *fakeExtension) SendMsg(m any) error {
	f.sent <- proto.Clone(m.(*handlerrpc.ServerMessage)).(*handlerrpc.ServerMessage)
	return nil
}

func (f *fakeExtension) RecvMsg(m any) error {
	select {
	case msg, ok := <-f.recv:
		if !ok {
			return io.EOF
		}
		proto.Merge(m.(*handlerrpctest.TestMessage), msg)
		return nil
	case <-f.ctx.Done():
		return f.ctx.Err()
	}
}

func newFakeExtension(
	t *testing.T, opts ...Option,
) (*fakeExtension, *ClientStream[*handlerrpctest.TestMessage]) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeExtension{
		t:         t,
		ctx:       ctx,
		sent:      make(chan *handlerrpc.ServerMessage, 64),
		recv:      make(chan *handlerrpctest.TestMessage),
		published: make(chan term.Event, 64),
	}
	client := NewClientStream(ctx, f, func() *handlerrpctest.TestMessage {
		return new(handlerrpctest.TestMessage)
	}, func(ev term.Event) error {
		f.published <- ev
		return nil
	}, opts...)
	done := make(chan struct{})
	go debug.CapturePanicReport(func() {
		defer close(done)
		_ = client.ReceiveMessages()
	})
	t.Cleanup(func() {
		f.close()
		cancel()
		<-done
	})
	return f, client
}

func (f *fakeExtension) close() {
	f.closeOnce.Do(func() { close(f.recv) })
}

func (f *fakeExtension) next(typ handlerrpc.MessageType) *handlerrpc.ServerMessage {
	f.t.Helper()
	for {
		select {
		case msg := <-f.sent:
			if msg.GetType() == typ {
				return msg
			}
		case <-time.After(testTimeout):
			f.t.Fatalf("no %v message was sent", typ)
		}
	}
}

func (f *fakeExtension) respond(resp *handlerrpc.DrawStreamResponse) {
	f.t.Helper()
	f.answer(resp)
	assert.Equal(f.t, 1, f.redraws(), "the response did not trigger one redraw")
}

// answer sends resp and returns once the client processed it.
func (f *fakeExtension) answer(resp *handlerrpc.DrawStreamResponse) {
	f.recv <- &handlerrpctest.TestMessage{Type: handlerrpc.MessageType_Draw, Draw: resp}
	f.sync()
}

// redraws returns how many redraws were published since the last call.
func (f *fakeExtension) redraws() int {
	f.t.Helper()
	var n int
	for {
		select {
		case ev := <-f.published:
			if assert.Equal(f.t, term.Event{Type: term.EventInterrupt}, ev) {
				n++
			}
		default:
			return n
		}
	}
}

// requests returns how many draw requests were sent since the last call.
func (f *fakeExtension) requests() int {
	var n int
	for {
		select {
		case msg := <-f.sent:
			if msg.GetType() == handlerrpc.MessageType_Draw {
				n++
			}
		default:
			return n
		}
	}
}

func (f *fakeExtension) stream(records ...*handlerrpc.ImageUpload) {
	for _, rec := range records {
		f.recv <- &handlerrpctest.TestMessage{
			Type: handlerrpc.MessageType_Draw,
			Draw: &handlerrpc.DrawStreamResponse{More: true, Uploads: []*handlerrpc.ImageUpload{rec}},
		}
	}
}

func (f *fakeExtension) sync() {
	f.recv <- &handlerrpctest.TestMessage{Type: handlerrpc.MessageType_Resize}
}

func (f *fakeExtension) start(
	client *ClientStream[*handlerrpctest.TestMessage], w term.Writer,
) (*handlerrpc.ResizeStreamRequest, *handlerrpc.DrawStreamRequest) {
	f.t.Helper()
	client.Resize(4, 2)
	resize := f.next(handlerrpc.MessageType_Resize).GetResize()
	assert.Nil(f.t, resize.GetGraphics(), "no frame has told the cell size yet")
	client.Draw(w)
	for {
		select {
		case msg := <-f.sent:
			switch msg.GetType() {
			case handlerrpc.MessageType_Resize:
				resize = msg.GetResize()
			case handlerrpc.MessageType_Draw:
				return resize, msg.GetDraw()
			}
		case <-time.After(testTimeout):
			f.t.Fatal("the first frame did not request a draw")
		}
	}
}

func upload(t *testing.T, dir, name string, pix []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), pix, 0o600))
}

func cells(width, height int) *termrpc.PackedCells {
	n := width * height
	p := &termrpc.PackedCells{
		Width: uint32(width), Height: uint32(height),
		Chars: make([]uint32, n), Fg: make([]uint32, n), Bg: make([]uint32, n),
		Attrs: make([]uint32, n), Widths: make([]uint32, n), Bytes: make([]uint32, n),
	}
	for i := range n {
		p.Chars[i], p.Widths[i], p.Bytes[i] = 'x', 1, 1
	}
	return p
}

func frameAt(ctx context.Context, width, height float64) *handlerrpctest.ImageRecorder {
	return &handlerrpctest.ImageRecorder{Ctx: term.ContextWithCellPixelSize(ctx, width, height)}
}

func frame(ctx context.Context) *handlerrpctest.ImageRecorder {
	return frameAt(ctx, 8.5, 17.25)
}

func arenaGraphics(t *testing.T) GraphicsConfig {
	return GraphicsConfig{ArenaRoot: t.TempDir()}
}

func streamGraphics(maxBytes uint64) GraphicsConfig {
	return GraphicsConfig{StreamPixels: true, MaxBytes: maxBytes}
}

func TestClientStreamAdvertisesGraphics(t *testing.T) {
	tests := []struct {
		name         string
		opts         []Option
		unsized      bool
		wantGraphics bool
		wantArena    bool
	}{
		{name: "without graphics"},
		{
			name:    "for frames without a cell pixel size, as in the TUI",
			opts:    []Option{WithGraphics(GraphicsConfig{})},
			unsized: true,
		},
		{
			name:         "with an arena",
			opts:         []Option{WithGraphics(arenaGraphics(t))},
			wantGraphics: true,
			wantArena:    true,
		},
		{
			name:         "streaming pixels",
			opts:         []Option{WithGraphics(streamGraphics(0))},
			wantGraphics: true,
		},
		{
			name: "when the arena cannot be created",
			opts: []Option{WithGraphics(GraphicsConfig{
				ArenaRoot: filepath.Join(t.TempDir(), "missing"),
			})},
		},
		{
			name:         "by default, with an arena only where memory backs it",
			opts:         []Option{WithGraphics(GraphicsConfig{})},
			wantGraphics: true,
			wantArena:    runtime.GOOS == "linux",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext, client := newFakeExtension(t, tt.opts...)
			w := frame(context.Background())
			if tt.unsized {
				w = new(handlerrpctest.ImageRecorder)
			}
			resize, _ := ext.start(client, w)
			assert.EqualValues(t, 4, resize.GetWidth())
			assert.EqualValues(t, 2, resize.GetHeight())
			g := resize.GetGraphics()
			if !tt.wantGraphics {
				assert.Nil(t, g)
				return
			}
			require.NotNil(t, g)
			assert.Equal(t, 8.5, g.GetCellWidth(), "the frame's cell size must be sent unrounded")
			assert.Equal(t, 17.25, g.GetCellHeight())
			assert.EqualValues(t, DefaultMaxImageBytes, g.GetMaxBytes())
			if !tt.wantArena {
				assert.Empty(t, g.GetArenaDir())
				return
			}
			info, err := os.Stat(g.GetArenaDir())
			require.NoError(t, err)
			assert.True(t, info.IsDir())
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(),
				"the arena must be private to the user")

			ext.close()
			assert.Eventually(t, func() bool {
				_, err := os.Stat(g.GetArenaDir())
				return os.IsNotExist(err)
			}, testTimeout, 10*time.Millisecond,
				"the end of the stream must delete the arena")
		})
	}
}

func TestClientStreamDrawsImages(t *testing.T) {
	ext, client := newFakeExtension(t, WithGraphics(arenaGraphics(t)))
	resize, req := ext.start(client, frame(context.Background()))
	arena := resize.GetGraphics().GetArenaDir()
	require.NotEmpty(t, arena)
	assert.True(t, req.GetCellsUnchangedOk())
	assert.Zero(t, req.GetImageAck())

	v1 := handlerrpctest.Gradient(8, 4, 1)
	upload(t, arena, "1-0", v1.Pix)
	placement := &handlerrpc.ImagePlacement{Id: 5, Version: 1, Width: 4, Height: 2}
	ext.respond(&handlerrpc.DrawStreamResponse{
		Packed:  cells(4, 2),
		Uploads: []*handlerrpc.ImageUpload{{Id: 5, Version: 1, Seq: 1, File: "1-0", Width: 8, Height: 4}},
		Images:  []*handlerrpc.ImagePlacement{placement},
	})

	first := frame(context.Background())
	client.Draw(first)
	assert.Equal(t, 8, first.Cells)
	assert.Zero(t, first.CellsAfterImage, "the cells must be written before the images")
	require.Len(t, first.Images, 1)
	got := first.Images[0]
	assert.Equal(t, uint64(1), got.Version)
	assert.Equal(t, 4, got.Width)
	assert.Equal(t, 2, got.Height)
	assert.Equal(t, v1.Pix, got.Pix)
	assert.Equal(t, v1.Rect, got.Src.Bounds())

	cached := frame(context.Background())
	client.Draw(cached)
	require.Len(t, cached.Images, 1, "a redraw of the same frame must place the image again")
	assert.Equal(t, got.ID, cached.Images[0].ID)
	assert.Same(t, got.Src, cached.Images[0].Src)
	req = ext.next(handlerrpc.MessageType_Draw).GetDraw()
	assert.EqualValues(t, 1, req.GetImageAck(), "the next request must ack the upload read")

	ext.answer(&handlerrpc.DrawStreamResponse{
		CellsUnchanged: true,
		Images:         []*handlerrpc.ImagePlacement{placement},
	})
	unchanged := frame(context.Background())
	client.Draw(unchanged)
	assert.Equal(t, 8, unchanged.Cells, "unchanged cells must be drawn from the last frame")
	require.Len(t, unchanged.Images, 1)
	assert.Equal(t, got.ID, unchanged.Images[0].ID)
	assert.Equal(t, v1.Pix, unchanged.Images[0].Pix)

	ext.respond(&handlerrpc.DrawStreamResponse{
		Packed:   cells(4, 2),
		Released: []uint64{5},
	})
	released := frame(context.Background())
	client.Draw(released)
	assert.Empty(t, released.Images)
	client.mu.Lock()
	assert.Empty(t, client.images.images, "a released image must free its pixels")
	client.mu.Unlock()
}

func TestClientStreamDrawsStreamedImages(t *testing.T) {
	ext, client := newFakeExtension(t, WithGraphics(streamGraphics(0)))
	ext.start(client, frame(context.Background()))
	record := func(version, seq uint64, pix []byte, from, to int) *handlerrpc.ImageUpload {
		return &handlerrpc.ImageUpload{
			Id: 5, Version: version, Seq: seq, Width: 8, Height: 4,
			Offset: uint64(from), Data: pix[from:to],
		}
	}

	v1 := handlerrpctest.Gradient(8, 4, 1)
	ext.stream(record(1, 1, v1.Pix, 0, 50), record(1, 1, v1.Pix, 50, len(v1.Pix)))
	ext.sync()
	assert.Zero(t, ext.redraws(), "streamed records must wait for the draw's response")
	ext.respond(&handlerrpc.DrawStreamResponse{
		Packed: cells(4, 2),
		Images: []*handlerrpc.ImagePlacement{{Id: 5, Version: 1, Width: 4, Height: 2}},
	})

	first := frame(context.Background())
	client.Draw(first)
	assert.Equal(t, 8, first.Cells)
	assert.Zero(t, first.CellsAfterImage, "the cells must be written before the images")
	require.Len(t, first.Images, 1)
	assert.Equal(t, v1.Pix, first.Images[0].Pix)
	assert.Equal(t, v1.Rect, first.Images[0].Src.Bounds())

	cached := frame(context.Background())
	client.Draw(cached)
	require.Len(t, cached.Images, 1, "a redraw of the same frame must place the image again")
	assert.Same(t, first.Images[0].Src, cached.Images[0].Src)

	v2 := handlerrpctest.Gradient(8, 4, 2)
	ext.stream(record(2, 2, v2.Pix, 0, len(v2.Pix)))
	ext.respond(&handlerrpc.DrawStreamResponse{
		CellsUnchanged: true,
		Images:         []*handlerrpc.ImagePlacement{{Id: 5, Version: 2, Width: 4, Height: 2}},
	})
	bumped := frame(context.Background())
	client.Draw(bumped)
	assert.Equal(t, 8, bumped.Cells)
	require.Len(t, bumped.Images, 1)
	assert.Equal(t, first.Images[0].ID, bumped.Images[0].ID)
	assert.Equal(t, v2.Pix, bumped.Images[0].Pix)
}

func TestClientStreamDropsStreamedPixelsPastTheBudget(t *testing.T) {
	pix := handlerrpctest.Gradient(2, 2, 1).Pix
	ext, client := newFakeExtension(t, WithGraphics(streamGraphics(uint64(len(pix)))))
	ext.start(client, frame(context.Background()))
	upload := func(version, seq uint64) *handlerrpc.ImageUpload {
		return &handlerrpc.ImageUpload{
			Id: 1, Version: version, Seq: seq, Width: 2, Height: 2, Data: pix,
		}
	}
	placed := func(version uint64) []*handlerrpc.ImagePlacement {
		return []*handlerrpc.ImagePlacement{{Id: 1, Version: version, Width: 4, Height: 2}}
	}

	// Two uploads in one frame exceed the budget, though only the last is kept.
	ext.stream(upload(1, 1), upload(2, 2))
	ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2), Images: placed(2)})
	w := frame(context.Background())
	client.Draw(w)
	assert.Equal(t, 8, w.Cells, "the frame's cells must still be drawn")
	assert.Empty(t, w.Images, "pixels past the budget must not be held")

	ext.stream(upload(3, 3))
	ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2), Images: placed(3)})
	w = frame(context.Background())
	client.Draw(w)
	require.Len(t, w.Images, 1, "the next frame within the budget must be shown")
	assert.Equal(t, pix, w.Images[0].Pix)
}

func TestClientStreamImageIDsAreUniqueAcrossStreams(t *testing.T) {
	pix := handlerrpctest.Gradient(2, 2, 1).Pix
	var ids []term.ImageID
	for range 2 {
		ext, client := newFakeExtension(t, WithGraphics(streamGraphics(0)))
		ext.start(client, frame(context.Background()))
		ext.stream(&handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, Width: 2, Height: 2, Data: pix})
		ext.respond(&handlerrpc.DrawStreamResponse{
			Packed: cells(4, 2),
			Images: []*handlerrpc.ImagePlacement{{Id: 1, Version: 1, Width: 4, Height: 2}},
		})
		w := frame(context.Background())
		client.Draw(w)
		require.Len(t, w.Images, 1)
		ids = append(ids, w.Images[0].ID)
	}
	assert.NotEqual(t, ids[0], ids[1],
		"writers key retained pixels by id, which extensions number from scratch")
}

func TestClientStreamTellsTheExtensionWhatItDrawsFrom(t *testing.T) {
	t.Run("a cell pixel size that changes without the size in cells", func(t *testing.T) {
		ext, client := newFakeExtension(t, WithGraphics(GraphicsConfig{}))
		ext.start(client, frameAt(context.Background(), 8, 16))
		ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})

		client.Draw(frameAt(context.Background(), 10.5, 21))
		resize := ext.next(handlerrpc.MessageType_Resize).GetResize()
		assert.EqualValues(t, 4, resize.GetWidth())
		assert.EqualValues(t, 2, resize.GetHeight())
		assert.Equal(t, 10.5, resize.GetGraphics().GetCellWidth())
		assert.Equal(t, 21.0, resize.GetGraphics().GetCellHeight())
		ext.next(handlerrpc.MessageType_Draw)
	})

	t.Run("frames that stop carrying the cell pixel size", func(t *testing.T) {
		ext, client := newFakeExtension(t, WithGraphics(GraphicsConfig{}))
		ext.start(client, frame(context.Background()))
		ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})

		client.Draw(&handlerrpctest.ImageRecorder{Ctx: context.Background()})
		resize := ext.next(handlerrpc.MessageType_Resize).GetResize()
		assert.Nil(t, resize.GetGraphics(), "the extension must stop placing images")
		ext.next(handlerrpc.MessageType_Draw)
	})

	t.Run("not a new cell pixel size without graphics", func(t *testing.T) {
		ext, client := newFakeExtension(t)
		ext.start(client, frame(context.Background()))
		ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})

		client.Draw(frameAt(context.Background(), 10.5, 21))
		for len(ext.sent) > 0 {
			assert.NotEqual(t, handlerrpc.MessageType_Resize, (<-ext.sent).GetType())
		}
	})

	t.Run("a window focus that changes while it renders", func(t *testing.T) {
		focused := func(focus bool) term.Writer {
			return frame(term.ContextWithWindowFocus(context.Background(), focus))
		}
		ext, client := newFakeExtension(t)
		_, draw := ext.start(client, focused(true))
		assert.Equal(t, handlerrpc.WindowFocus_WindowFocusFocused, draw.GetWindowFocus())
		ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})
		client.Draw(focused(true))
		ext.next(handlerrpc.MessageType_Draw)

		client.Draw(focused(false))
		ext.answer(&handlerrpc.DrawStreamResponse{CellsUnchanged: true})
		draw = ext.next(handlerrpc.MessageType_Draw).GetDraw()
		assert.Equal(t, handlerrpc.WindowFocus_WindowFocusUnfocused, draw.GetWindowFocus())
	})
}

func TestClientStreamKeepsOneRequestInFlight(t *testing.T) {
	unchanged := &handlerrpc.DrawStreamResponse{CellsUnchanged: true}
	ext, client := newFakeExtension(t)
	ext.start(client, frame(context.Background()))
	ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})

	client.Draw(frame(context.Background()))
	require.Equal(t, 1, ext.requests())
	for range 50 {
		w := frame(context.Background())
		client.Draw(w)
		assert.Equal(t, 8, w.Cells, "the last frame must be drawn meanwhile")
	}
	assert.Zero(t, ext.requests())

	ext.answer(unchanged)
	assert.Equal(t, 1, ext.requests(), "those draws are owed a frame rendered after them")
	assert.Zero(t, ext.redraws())

	ext.answer(unchanged)
	assert.Zero(t, ext.requests())
	assert.Zero(t, ext.redraws())
}

func TestClientStreamRedrawsForWhatChanged(t *testing.T) {
	const width, height = 4, 2
	packed := func(edit func(*termrpc.PackedCells)) *termrpc.PackedCells {
		p := cells(width, height)
		if edit != nil {
			edit(p)
		}
		return p
	}
	rows := func(text string) []*termrpc.CellRow {
		row := new(termrpc.CellRow)
		for _, r := range text {
			var c termrpc.Cell
			c.FromModel(term.Cell{Ch: r, Width: 1})
			row.Cells = append(row.Cells, &c)
		}
		return []*termrpc.CellRow{row}
	}
	cursor := func(x int32) *handlerrpc.DrawStreamResponse_Cursor {
		return &handlerrpc.DrawStreamResponse_Cursor{
			Position: &termrpc.Coordinates{X: x}, Show: true,
		}
	}
	placed := func(version uint64) []*handlerrpc.ImagePlacement {
		return []*handlerrpc.ImagePlacement{{Id: 1, Version: version, Width: 1, Height: 1}}
	}
	draw := func(resp *handlerrpc.DrawStreamResponse) *handlerrpctest.TestMessage {
		return &handlerrpctest.TestMessage{Type: handlerrpc.MessageType_Draw, Draw: resp}
	}
	cursorAt := func(x int32) *handlerrpctest.TestMessage {
		return &handlerrpctest.TestMessage{
			Type: handlerrpc.MessageType_Cursor,
			Cursor: &handlerrpc.CursorStreamResponse{
				Position: &termrpc.Coordinates{X: x}, Show: true,
			},
		}
	}
	dimensions := func(w int32) *handlerrpctest.TestMessage {
		return &handlerrpctest.TestMessage{
			Type:       handlerrpc.MessageType_Dimensions,
			Dimensions: &handlerrpc.DimensionsStreamResponse{Width: w, Height: 1},
		}
	}
	type answer = []*handlerrpctest.TestMessage

	tests := []struct {
		name        string
		first, next answer
		want        int
	}{
		{
			name:  "nothing, for cells that did not",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil)})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{CellsUnchanged: true})},
		},
		{
			name:  "nothing, for the same cells sent again",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil)})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil)})},
		},
		{
			name:  "nothing, for the same rows sent again",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Rows: rows("abcd")})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{Rows: rows("abcd")})},
		},
		{
			name: "nothing, for the same cursor and images",
			first: answer{draw(&handlerrpc.DrawStreamResponse{
				Packed: packed(nil), Cursor: cursor(1), Images: placed(1),
			})},
			next: answer{draw(&handlerrpc.DrawStreamResponse{
				CellsUnchanged: true, Cursor: cursor(1), Images: placed(1),
			})},
		},
		{
			name:  "nothing, for the same cursor and dimensions sent apart",
			first: answer{cursorAt(1), dimensions(3), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
			next:  answer{cursorAt(1), dimensions(3), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
		},
		{
			name:  "a cell",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil)})},
			next: answer{draw(&handlerrpc.DrawStreamResponse{
				Packed: packed(func(p *termrpc.PackedCells) { p.Bg[7] = 1 }),
			})},
			want: 1,
		},
		{
			name:  "a row",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Rows: rows("abcd")})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{Rows: rows("abcx")})},
			want:  1,
		},
		{
			name:  "the cursor alone",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil), Cursor: cursor(1)})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{CellsUnchanged: true, Cursor: cursor(2)})},
			want:  1,
		},
		{
			name:  "the cursor alone, sent apart",
			first: answer{cursorAt(1), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
			next:  answer{cursorAt(2), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
			want:  1,
		},
		{
			name:  "the dimensions alone",
			first: answer{dimensions(3), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
			next:  answer{dimensions(4), draw(&handlerrpc.DrawStreamResponse{Rows: rows("a")})},
			want:  1,
		},
		{
			name:  "an image alone",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil), Images: placed(1)})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{CellsUnchanged: true, Images: placed(2)})},
			want:  1,
		},
		{
			name:  "nothing, but the extension has a newer frame",
			first: answer{draw(&handlerrpc.DrawStreamResponse{Packed: packed(nil)})},
			next:  answer{draw(&handlerrpc.DrawStreamResponse{CellsUnchanged: true, Redraw: true})},
			want:  1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext, client := newFakeExtension(t)
			ext.start(client, frame(context.Background()))
			for _, msg := range tt.first {
				ext.recv <- msg
			}
			ext.sync()
			require.Equal(t, 1, ext.redraws(), "the first frame is always new")

			client.Draw(frame(context.Background()))
			require.Equal(t, 1, ext.requests())
			for _, msg := range tt.next {
				ext.recv <- msg
			}
			ext.sync()
			assert.Equal(t, tt.want, ext.redraws())
			assert.Zero(t, ext.requests())
		})
	}

	t.Run("the size alone", func(t *testing.T) {
		ext, client := newFakeExtension(t)
		ext.start(client, frame(context.Background()))
		ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})

		client.Resize(5, 2)
		client.Draw(frame(context.Background()))
		ext.respond(&handlerrpc.DrawStreamResponse{CellsUnchanged: true})
	})
}

func TestClientStreamShowsAChangePublishedWhileItRenders(t *testing.T) {
	ext, client := newFakeExtension(t)
	ext.start(client, frame(context.Background()))
	ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(4, 2)})
	client.Draw(frame(context.Background()))
	require.Equal(t, 1, ext.requests())

	// The extension rendered its answer, changed, and asked for this draw.
	client.Draw(frame(context.Background()))
	ext.answer(&handlerrpc.DrawStreamResponse{CellsUnchanged: true})
	require.Equal(t, 1, ext.requests(), "the change would never be asked for")

	ext.respond(&handlerrpc.DrawStreamResponse{Packed: cells(3, 2)})
	w := frame(context.Background())
	client.Draw(w)
	assert.Equal(t, 6, w.Cells)
}

func TestClientStreamsOfAWindowSettle(t *testing.T) {
	type pane struct {
		// first and then are how many steps the pane takes to answer its
		// first request and the ones after.
		first, then int
	}
	tests := []struct {
		name  string
		panes []pane
		// draws is how many times a frame draws each pane, as one that a
		// shader shades is drawn into a buffer too.
		draws int
	}{
		{"one", []pane{{1, 1}}, 1},
		{"one that a frame draws twice", []pane{{1, 1}}, 2},
		{"two that answer together", []pane{{2, 2}, {2, 2}}, 1},
		{"two that answer in turns", []pane{{3, 4}, {5, 4}}, 1},
		{"a fast and a slow one", []pane{{1, 1}, {7, 5}}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type stream struct {
				pane
				ext      *fakeExtension
				client   *ClientStream[*handlerrpctest.TestMessage]
				answered bool
				due      int
			}
			var streams []*stream
			for _, p := range tt.panes {
				ext, client := newFakeExtension(t)
				client.Resize(4, 2)
				streams = append(streams, &stream{pane: p, ext: ext, client: client, due: -1})
			}

			const steps = 200
			var frames int
			redraw := true
			for step := range steps {
				if redraw {
					frames++
					for _, s := range streams {
						for range tt.draws {
							s.client.Draw(frame(context.Background()))
						}
					}
				}
				redraw = false
				for _, s := range streams {
					if s.due == step {
						resp := &handlerrpc.DrawStreamResponse{CellsUnchanged: s.answered}
						if !s.answered {
							resp.Packed = cells(4, 2)
						}
						s.answered, s.due = true, -1
						s.ext.answer(resp)
					}
					redraw = s.ext.redraws() > 0 || redraw
					if s.ext.requests() > 0 {
						latency := s.first
						if s.answered {
							latency = s.then
						}
						s.due = step + latency
					}
				}
			}
			assert.LessOrEqual(t, frames, 1+len(streams), "a frame each for what changed")
			for i, s := range streams {
				assert.Equal(t, -1, s.due, "pane %d is still asked for frames", i)
			}
		})
	}
}

func TestClientStreamSendsTheWindowFocus(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
		want handlerrpc.WindowFocus
	}{
		{name: "unspecified when the host doesn't tell it", ctx: context.Background()},
		{
			name: "focused",
			ctx:  term.ContextWithWindowFocus(context.Background(), true),
			want: handlerrpc.WindowFocus_WindowFocusFocused,
		},
		{
			name: "unfocused",
			ctx:  term.ContextWithWindowFocus(context.Background(), false),
			want: handlerrpc.WindowFocus_WindowFocusUnfocused,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext, client := newFakeExtension(t)
			_, draw := ext.start(client, frame(tt.ctx))
			assert.Equal(t, tt.want, draw.GetWindowFocus())
		})
	}
}

func TestClientStreamSurvivesABadUpload(t *testing.T) {
	ext, client := newFakeExtension(t, WithGraphics(arenaGraphics(t)))
	resize, _ := ext.start(client, frame(context.Background()))
	arena := resize.GetGraphics().GetArenaDir()

	good := handlerrpctest.Gradient(2, 2, 3)
	upload(t, arena, "2-0", good.Pix)
	ext.respond(&handlerrpc.DrawStreamResponse{
		Packed: cells(4, 2),
		Uploads: []*handlerrpc.ImageUpload{
			{Id: 1, Version: 1, Seq: 1, File: "../escape", Width: 2, Height: 2},
			{Id: 2, Version: 1, Seq: 2, File: "2-0", Width: 2, Height: 2},
		},
		Images: []*handlerrpc.ImagePlacement{
			{Id: 1, Version: 1, Width: 1, Height: 1},
			{Id: 2, Version: 1, Width: 1, Height: 1},
		},
	})
	w := frame(context.Background())
	client.Draw(w)
	require.Len(t, w.Images, 1, "only the valid upload must be placed")
	assert.Equal(t, good.Pix, w.Images[0].Pix)

	client.Draw(frame(context.Background()))
	req := ext.next(handlerrpc.MessageType_Draw).GetDraw()
	assert.EqualValues(t, 2, req.GetImageAck(), "a dropped upload is acked like any other")
}

// newServedClientStream serves h, as an extension does, to the
// ClientStream it returns.
func newServedClientStream(
	t *testing.T, h handlerrpc.Handler,
) *ClientStream[*handlerrpctest.TestMessage] {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	// Draw sends while holding the lock the receiver needs, so a pipe
	// that fills up would deadlock where gRPC's buffering does not.
	toExt, toHost := make(chan proto.Message, 1<<16), make(chan proto.Message, 1<<16)
	newT := func() *handlerrpctest.TestMessage { return new(handlerrpctest.TestMessage) }
	client := NewClientStream(ctx, pipeEnd{ctx: ctx, send: toExt, recv: toHost}, newT,
		func(term.Event) error { return nil })
	server := handlerrpc.NewServerStream(pipeEnd{ctx: ctx, send: toHost, recv: toExt}, h, newT)
	var wg sync.WaitGroup
	wg.Add(2)
	go debug.CapturePanicReport(func() {
		defer wg.Done()
		server.ReceiveMessages()
	})
	go debug.CapturePanicReport(func() {
		defer wg.Done()
		_ = client.ReceiveMessages()
	})
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return client
}

func TestClientStreamPointerLeaves(t *testing.T) {
	for _, size := range [][2]int{{60, 15}, {1, 1}} {
		h := newMouseRecorder()
		client := newServedClientStream(t, h)
		handlertest.RunPointerLeaves(t, client, size[0], size[1])

		_, handled := client.Handle(term.Event{Type: term.EventMouse, MouseX: -7, MouseY: size[1] + 3})
		assert.True(t, handled)
		require.Eventually(t, func() bool {
			got, ok := h.last()
			return ok && got.Key == 0 && got.MouseX == -7 && got.MouseY == size[1]+3
		}, testTimeout, time.Millisecond, "the leave reaches the extension outside it")
	}
}
