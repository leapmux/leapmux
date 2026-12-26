package service

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sync/singleflight"
)

// byteCache keeps recently built values in memory up to a total size and a number
// of entries. It discards the value that nobody read for the longest time.
// Concurrent requests for one key build the value once.
//
// Use it only for a value that the caller can build again from the database, under
// a key that changes with the content. It checks no permission, so authorize the
// caller before each read.
type byteCache[V any] struct {
	maxBytes   int
	maxEntries int
	size       func(V) int

	builds  singleflight.Group
	mu      sync.Mutex
	bytes   int
	recent  *list.List // of *byteCacheEntry[V], the most recently read first
	entries map[string]*list.Element
}

type byteCacheEntry[V any] struct {
	key   string
	value V
}

func newByteCache[V any](maxBytes, maxEntries int, size func(V) int) *byteCache[V] {
	return &byteCache[V]{
		maxBytes: maxBytes, maxEntries: maxEntries, size: size,
		recent: list.New(), entries: make(map[string]*list.Element),
	}
}

// errAbandonedBuild marks the failure of a build whose caller went away. Such a
// failure says nothing about the value.
var errAbandonedBuild = errors.New("the caller of the build went away")

// load returns the value under key and builds it when the cache does not hold it.
// It never stores an error, so the next call tries again.
//
// A build runs with the context of the caller that started it. When that caller
// goes away, the build can fail, and each caller that waited for it builds again.
func (c *byteCache[V]) load(ctx context.Context, key string, build func() (V, error)) (V, error) {
	for {
		value, err := c.loadShared(ctx, key, build)
		if errors.Is(err, errAbandonedBuild) && ctx.Err() == nil {
			continue
		}
		return value, err
	}
}

// loadShared returns the value under key, or joins the build of key that already
// runs, or starts that build. A waiting caller returns promptly when its own
// context ends instead of waiting for another caller's build to finish.
func (c *byteCache[V]) loadShared(ctx context.Context, key string, build func() (V, error)) (V, error) {
	if value, ok := c.get(key); ok {
		return value, nil
	}
	if err := ctx.Err(); err != nil {
		var absent V
		return absent, err
	}
	ch := c.builds.DoChan(key, func() (any, error) {
		if value, ok := c.get(key); ok {
			return value, nil
		}
		value, err := build()
		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("%w: %w", errAbandonedBuild, err)
			}
			return value, err
		}
		c.put(key, value)
		return value, nil
	})
	select {
	case <-ctx.Done():
		var absent V
		return absent, ctx.Err()
	case res := <-ch:
		value, _ := res.Val.(V)
		return value, res.Err
	}
}

func (c *byteCache[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		var absent V
		return absent, false
	}
	c.recent.MoveToFront(element)
	return element.Value.(*byteCacheEntry[V]).value, true
}

func (c *byteCache[V]) put(key string, value V) {
	size := c.size(value)
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[key]; ok {
		c.removeLocked(element)
	}
	c.entries[key] = c.recent.PushFront(&byteCacheEntry[V]{key: key, value: value})
	c.bytes += size
	for c.bytes > c.maxBytes || c.recent.Len() > c.maxEntries {
		c.removeLocked(c.recent.Back())
	}
}

func (c *byteCache[V]) removeLocked(element *list.Element) {
	entry := element.Value.(*byteCacheEntry[V])
	c.recent.Remove(element)
	delete(c.entries, entry.key)
	c.bytes -= c.size(entry.value)
}

// purge discards every value.
func (c *byteCache[V]) purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recent.Init()
	clear(c.entries)
	c.bytes = 0
}
