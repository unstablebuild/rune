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

package tailnet

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
)

// busNotify is a message of the Tailscale client's notification bus.
// NetMap is whether it carried the whole network map, which clients
// before 1.104 send and the client library no longer declares.
type busNotify struct {
	ipn.Notify
	NetMap jsonPresent
}

// jsonPresent records whether a JSON value other than null was there,
// without keeping it.
type jsonPresent bool

func (p *jsonPresent) UnmarshalJSON(b []byte) error {
	*p = string(b) != "null"
	return nil
}

// bus is a subscription to the Tailscale client's notification bus.
type bus struct {
	ctx context.Context
	res *http.Response
	dec *json.Decoder
}

// busRefusedError is the Tailscale client turning a subscription down.
type busRefusedError struct {
	// status is the HTTP status of its answer.
	status int
	// version is the client's own, as it reported it.
	version string
	msg     string
}

func (e *busRefusedError) Error() string { return e.msg }

// watchBus subscribes to the Tailscale client's notification bus with
// mask. Unlike the client library's, it reads messages whatever the
// version of the client, and reports why the client turned the
// subscription down, as a *busRefusedError.
func watchBus(ctx context.Context, lc *local.Client, mask ipn.NotifyWatchOpt) (*bus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+apitype.LocalAPIHost+"/localapi/v0/watch-ipn-bus?mask="+
			strconv.FormatUint(uint64(mask), 10), nil)
	if err != nil {
		return nil, err
	}
	res, err := lc.DoLocalRequest(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		msg := res.Status
		if text := strings.TrimSpace(string(body)); text != "" {
			msg = fmt.Sprintf("%s: %s", res.Status, text)
		}
		return nil, &busRefusedError{
			status:  res.StatusCode,
			version: res.Header.Get("Tailscale-Version"),
			msg:     msg,
		}
	}
	return &bus{ctx: ctx, res: res, dec: json.NewDecoder(res.Body)}, nil
}

// next decodes the next message into v.
func (b *bus) next(v any) error {
	if err := b.dec.Decode(v); err != nil {
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		return err
	}
	return nil
}

func (b *bus) close() error {
	return b.res.Body.Close()
}
