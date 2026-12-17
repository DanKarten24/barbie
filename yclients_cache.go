package main

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"
)

// Only explicitly listed catalog GETs can enter the process cache.
// Slot data belongs to a single botRun, even when a trace ID is reused.
type slotCacheKey struct{}
type freshAvailabilityKey struct{}

func withSlotCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, slotCacheKey{}, &ycCache{})
}

func withFreshAvailability(ctx context.Context) context.Context {
	return withSlotCache(context.WithValue(ctx, freshAvailabilityKey{}, true))
}

func (b yclientsBooking) cacheFor(ctx context.Context, operation string) (*ycCache, time.Duration) {
	switch operation {
	case "eligible_branches":
		return b.store.catalog, time.Hour
	case "services":
		if ctx.Value(freshAvailabilityKey{}) == true {
			return nil, 0
		}
		return b.store.catalog, 15 * time.Minute
	case "masters":
		if ctx.Value(freshAvailabilityKey{}) == true {
			return nil, 0
		}
		return b.store.catalog, 10 * time.Minute
	case "schedule":
		return b.store.catalog, 3 * time.Minute
	case "slots":
		cache, _ := ctx.Value(slotCacheKey{}).(*ycCache)
		return cache, 0
	default:
		return nil, 0
	}
}

type ycCacheKey struct {
	tenant    int64
	operation string
	endpoint  string
	auth      [sha256.Size]byte
}

type ycEntry struct {
	ready   chan struct{}
	expires time.Time
	data    []byte
	total   int
	err     error
}

type ycCache struct {
	mu      sync.Mutex
	entries map[ycCacheKey]*ycEntry
	bytes   int
}

func (c *ycCache) invalidate(tenant int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if k.tenant == tenant {
			delete(c.entries, k)
			c.bytes -= len(e.data)
		}
	}
}

// The first reader performs the HTTP call in its own goroutine and trace.
// Waiters can cancel independently. A cancelled leader releases its waiters.
func (c *ycCache) acquire(ctx context.Context, key ycCacheKey) (*ycEntry, bool, error) {
	for {
		if ctx.Err() != nil {
			return nil, false, bookingError(BookingTimeout)
		}
		c.mu.Lock()
		if c.entries == nil {
			c.entries = make(map[ycCacheKey]*ycEntry)
		}
		e := c.entries[key]
		if e == nil || (!e.expires.IsZero() && !time.Now().Before(e.expires)) {
			if e != nil {
				c.bytes -= len(e.data)
			}
			e = &ycEntry{ready: make(chan struct{})}
			c.entries[key] = e
			c.mu.Unlock()
			return e, true, nil
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false, bookingError(BookingTimeout)
		case <-e.ready:
			if e.err != nil || e.data != nil {
				return e, false, e.err
			}
		}
	}
}

// Publish only a validated response. Decoding it separately for each caller
// keeps mutable slices and price pointers out of shared state.
func (c *ycCache) finish(key ycCacheKey, e *ycEntry, ttl time.Duration, data []byte, total int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(e.ready)
	e.data, e.total, e.err = data, total, err
	if c.entries[key] != e {
		return // credentials changed during the request
	}
	if err != nil || data == nil {
		delete(c.entries, key)
		return
	}
	now := time.Now()
	if ttl > 0 {
		e.expires = now.Add(ttl)
	}
	c.bytes += len(data)
	const maxBytes = 32 << 20
	for k, old := range c.entries {
		if old.data != nil && ((!old.expires.IsZero() && !now.Before(old.expires)) ||
			(k != key && (len(c.entries) > 2048 || c.bytes > maxBytes))) {
			c.bytes -= len(old.data)
			delete(c.entries, k)
		}
	}
}
