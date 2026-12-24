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

package imageuri

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/debug"
)

// maxLoads bounds the images a Cache reads at once.
const maxLoads = 8

// Spec names an image and how long its downloaded bytes are reused.
type Spec struct {
	URI string
	TTL time.Duration
}

// Refreshed is what Cache.Refresh read, for Cache.Install.
type Refreshed struct {
	Specs []Spec
	// Images holds, by the URI of their spec, only the assets that loaded.
	Images map[string]Asset
	// late holds, by the Resource of their specs, the reads still in
	// flight when Refresh returned.
	late map[string]*lateRead
}

// lateRead is a read of Cache.Refresh. asset and err are safe to read
// once done is closed.
type lateRead struct {
	done  chan struct{}
	asset Asset
	err   error
	// recorded is set, guarded by Refresh's lock, once the read is part
	// of Refreshed.Images or failed before Refresh returned.
	recorded bool
}

// Cache holds decoded images, and the programs of shader images, by URI
// for the components it makes. A component made for an image the cache
// holds draws it from its first frame. Components made for an image still
// loading share one load and draw it once it lands. URIs that differ only
// in their fragment share one entry, and so one read and one program.
// Safe for concurrent use.
type Cache struct {
	storage storageapi.Service
	sem     chan struct{}
	now     func() time.Time

	mu      sync.Mutex
	entries map[string]*entry
}

// entry is one asset of a Cache. Its fields are guarded by Cache.mu; asset
// and err are also safe to read once done is closed. An entry the cache
// maps always either loads or holds an image: a failed load is unmapped
// as it settles.
type entry struct {
	done    chan struct{}
	settled bool
	asset   Asset
	err     error
	ttl     time.Duration
	// loaded is when asset was read, for its ttl.
	loaded       time.Time
	revalidating bool
	// stale is what the cache held before, for components to draw while
	// the entry loads.
	stale Asset
}

// NewCache returns an empty cache that keeps the bytes it downloads in
// storage, which it uses as-is: the caller owns its partitioning and its
// lifetime.
func NewCache(storage storageapi.Service) *Cache {
	return &Cache{
		storage: storage,
		sem:     make(chan struct{}, maxLoads),
		now:     time.Now,
		entries: make(map[string]*entry),
	}
}

// Prefetch loads every image of specs that c neither holds nor is loading,
// and returns once all of them have settled or ctx ends. A load outlives
// ctx: components made meanwhile draw it once it lands. A load that fails
// is not kept, so the next use tries again.
func (c *Cache) Prefetch(ctx context.Context, specs []Spec) {
	pending := make([]*entry, 0, len(specs))
	for _, s := range specs {
		u, err := parseURI(s.URI)
		if err != nil {
			slog.Warn("imageuri: prefetch", "error", err)
			continue
		}
		res, _ := withoutFragment(u)
		pending = append(pending, c.join(res, s.TTL))
	}
	for _, e := range pending {
		select {
		case <-e.done:
		case <-ctx.Done():
			return
		}
	}
}

// Refresh reads every image of specs again, dropping the bytes storage
// holds for it. It reports to report, which may be nil, none read before
// it starts and then each one read. Specs whose URIs differ only in their
// fragment are read once, and count as one. It leaves c as it is;
// Install applies the result. It returns once every image is read or ctx
// ends, whichever comes first: the reads still in flight go on, are not
// reported, and land in c only once Install has applied the result.
func (c *Cache) Refresh(
	ctx context.Context, specs []Spec, report func(read, total int),
) Refreshed {
	r := Refreshed{
		Specs: specs, Images: make(map[string]Asset, len(specs)),
		late: make(map[string]*lateRead),
	}
	byResource := make(map[string][]Spec)
	var resources []string
	for _, s := range specs {
		res := Resource(s.URI)
		if _, ok := byResource[res]; !ok {
			resources = append(resources, res)
		}
		byResource[res] = append(byResource[res], s)
	}
	if report != nil {
		report(0, len(resources))
	}
	var (
		mu       sync.Mutex
		read     int
		returned bool
	)
	reads := make([]*lateRead, len(resources))
	for i, res := range resources {
		group := byResource[res]
		lr := &lateRead{done: make(chan struct{})}
		reads[i] = lr
		go debug.CapturePanicReport(func() {
			defer close(lr.done)
			ttl := group[0].TTL
			for _, s := range group[1:] {
				ttl = min(ttl, s.TTL)
			}
			c.sem <- struct{}{}
			// Not ctx: a read that ctx outlasts still replaces what the
			// cache holds once it lands.
			lr.asset, lr.err = refresh(context.Background(), res, ttl, c.storage)
			<-c.sem
			if lr.err != nil {
				slog.Warn("imageuri: refresh", "error", lr.err)
			}

			mu.Lock()
			defer mu.Unlock()
			if returned {
				return
			}
			lr.recorded = true
			if lr.err == nil {
				for _, s := range group {
					r.Images[s.URI] = lr.asset
				}
			}
			read++
			if report != nil {
				report(read, len(resources))
			}
		})
	}
wait:
	for _, lr := range reads {
		select {
		case <-lr.done:
		case <-ctx.Done():
			break wait
		}
	}
	mu.Lock()
	defer mu.Unlock()
	returned = true
	for i, lr := range reads {
		if !lr.recorded {
			r.late[resources[i]] = lr
		}
	}
	return r
}

// Install makes the images r read the ones c holds for their URIs, and
// forgets those of r.Specs whose read failed. An image whose read was
// still in flight when Refresh returned stays as c holds it until the
// read lands, and is then replaced, or forgotten if the read failed.
// Components made for it meanwhile draw what c held from their first
// frame, and swap in what lands. A load still in flight for one of
// r.Specs no longer updates c when it lands.
func (c *Cache) Install(r Refreshed) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	late := make(map[string]*entry)
	for _, s := range r.Specs {
		u, err := parseURI(s.URI)
		if err != nil {
			continue
		}
		res, _ := withoutFragment(u)
		key := res.String()
		if e := late[key]; e != nil {
			e.ttl = min(e.ttl, s.TTL)
			continue
		}
		asset, ok := r.Images[s.URI]
		lr := r.late[Resource(s.URI)]
		if !ok && lr != nil {
			select {
			case <-lr.done:
				asset, ok = lr.asset, lr.err == nil
			default:
				e := &entry{done: make(chan struct{}), ttl: s.TTL}
				if old := c.entries[key]; old != nil {
					e.ttl = min(e.ttl, old.ttl)
					e.stale = old.stale
					if old.settled {
						e.stale = old.asset
					}
				}
				c.entries[key], late[key] = e, e
				go debug.CapturePanicReport(func() {
					<-lr.done
					c.settle(key, e, lr.asset, lr.err)
				})
				continue
			}
		}
		if !ok {
			delete(c.entries, key)
			continue
		}
		ttl := s.TTL
		if old := c.entries[key]; old != nil && old.ttl < ttl {
			ttl = old.ttl
		}
		done := make(chan struct{})
		close(done)
		c.entries[key] = &entry{done: done, settled: true, asset: asset, ttl: ttl, loaded: now}
	}
}

// New returns a component that draws the image of uri as New does. The
// component draws it from its first frame when c holds it. Otherwise it
// joins c's load when it starts. An image held longer than ttl still draws
// at once, while c reads it again for the components made after. A shader
// takes the uniforms the fragment of uri sets, as New's does. While c reads
// again an image it held, after Refresh ran out of time, the component
// draws what c held from its first frame, and what the read gives once it
// lands, unless the read fails. interrupter may be nil.
func (c *Cache) New(
	uri string, ttl time.Duration, interrupter term.Interrupter, style Style,
) (*Component, error) {
	if ttl < 0 {
		return nil, fmt.Errorf("imageuri: negative ttl %s", ttl)
	}
	u, err := parseURI(uri)
	if err != nil {
		return nil, err
	}
	if interrupter == nil {
		interrupter = term.NopInterrupter()
	}
	res, fragment := withoutFragment(u)
	if asset, next := c.held(res, ttl); !asset.IsZero() {
		comp := newComponent(u.Redacted(), nil, interrupter, style)
		comp.fragment, comp.hostShader, comp.started = fragment, hostShader(uri), true
		if err := comp.setAsset(asset); err != nil {
			comp.err = err
			slog.Warn("imageuri: load image", "name", comp.name, "error", err)
		}
		if next != nil {
			go debug.CapturePanicReport(func() { follow(comp, next) })
		}
		return comp, nil
	}
	fetch := func(ctx context.Context) (Asset, error) {
		e := c.join(res, ttl)
		select {
		case <-e.done:
			return e.asset, e.err
		case <-ctx.Done():
			return Asset{}, ctx.Err()
		}
	}
	comp := newComponent(u.Redacted(), fetch, interrupter, style)
	comp.fragment, comp.hostShader = fragment, hostShader(uri)
	return comp, nil
}

// held returns the asset c holds for u, or the zero Asset if it holds none.
// While u loads in place of an asset c held before, it returns that one,
// and next, the entry that settles once the load lands.
func (c *Cache) held(u *url.URL, ttl time.Duration) (asset Asset, next *entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[u.String()]
	switch {
	case e == nil:
		return Asset{}, nil
	case !e.settled:
		if e.stale.IsZero() {
			return Asset{}, nil
		}
		return e.stale, e
	}
	c.use(u, e, ttl)
	return e.asset, nil
}

// follow shows in comp what e gives once it settles, unless comp is
// closed first or e fails, which leaves comp as it is.
func follow(comp *Component, e *entry) {
	select {
	case <-e.done:
	case <-comp.ctx.Done():
		return
	}
	if e.err == nil {
		comp.swap(e.asset)
	}
}

// join returns the entry of u, starting its load if c has none.
func (c *Cache) join(u *url.URL, ttl time.Duration) *entry {
	key := u.String()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		c.use(u, e, ttl)
		return e
	}
	e := &entry{done: make(chan struct{}), ttl: ttl}
	c.entries[key] = e
	go debug.CapturePanicReport(func() { c.load(u, e) })
	return e
}

// use records that e is wanted for ttl, and reads its image again when it
// is held longer than that. Bundled images never change, so they are
// never read again. c.mu must be held.
func (c *Cache) use(u *url.URL, e *entry, ttl time.Duration) {
	e.ttl = min(e.ttl, ttl)
	if !e.settled || e.revalidating || u.Scheme == "builtin" ||
		c.now().Before(e.loaded.Add(e.ttl)) {
		return
	}
	e.revalidating = true
	go debug.CapturePanicReport(func() { c.revalidate(u, e) })
}

func (c *Cache) load(u *url.URL, e *entry) {
	c.mu.Lock()
	ttl := e.ttl
	c.mu.Unlock()
	asset, err := c.read(u, ttl)
	c.settle(u.String(), e, asset, err)
}

// settle records what the load of e gave, forgetting e when the load
// failed and c maps it to key.
func (c *Cache) settle(key string, e *entry, asset Asset, err error) {
	c.mu.Lock()
	e.settled, e.asset, e.err, e.loaded = true, asset, err, c.now()
	if err != nil && c.entries[key] == e {
		delete(c.entries, key)
	}
	c.mu.Unlock()
	close(e.done)
}

// revalidate replaces stale with the image u names now, unless c has
// dropped stale meanwhile. stale stays when the read fails.
func (c *Cache) revalidate(u *url.URL, stale *entry) {
	c.mu.Lock()
	ttl := stale.ttl
	c.mu.Unlock()
	asset, err := c.read(u, ttl)

	key := u.String()
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	stale.revalidating = false
	if c.entries[key] != stale {
		return
	}
	if err != nil {
		slog.Warn("imageuri: read image again", "name", u.Redacted(), "error", err)
		stale.loaded = now
		return
	}
	done := make(chan struct{})
	close(done)
	c.entries[key] = &entry{done: done, settled: true, asset: asset, ttl: stale.ttl, loaded: now}
}

func (c *Cache) read(u *url.URL, ttl time.Duration) (Asset, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	if u.Scheme == "builtin" {
		img, err := readBuiltin(u)
		if err != nil {
			return Asset{}, err
		}
		return Asset{Image: img}, nil
	}
	return newCachedProvider(c.storage, ttl).asset(context.Background(), u)
}
